// Package parity is the `ci-parity` gate: the local `mise run ci` and the CI workflow must run
// the same tasks.
//
// [tasks.ci] promises "if this passes locally, it passes in CI". That promise goes quietly false
// the day someone adds a job to .github/workflows/ci.yml without adding the task to
// [tasks.ci].depends (or the reverse). This gate compares the two sets in both directions.
//
// Both sets are checked for emptiness first: a renamed workflow or a reshaped `depends` would
// otherwise compare nothing to nothing and pass, so an empty set is a layout error (exit 2).
package parity

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/aaldebs99/doppler/tools/xtask/internal/repo"
	"github.com/aaldebs99/doppler/tools/xtask/internal/report"
)

const (
	workflow   = ".github/workflows/ci.yml"
	miseConfig = ".mise/config.toml"
)

// Check runs `ci-parity` against the workflow and mise config in fsys.
func Check(fsys fs.FS) (*report.Report, error) {
	text, err := repo.Read(fsys, workflow)
	if err != nil {
		return nil, err
	}
	ci := workflowTasks(text)
	if text, err = repo.Read(fsys, miseConfig); err != nil {
		return nil, err
	}
	local, err := ciDepends(text)
	if err != nil {
		return nil, err
	}
	return evaluate(ci, local)
}

func isTaskChar(c rune) bool {
	return 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == ':' || c == '_' || c == '-'
}

// workflowTasks is every task invoked as `mise run <task>` in a workflow, sorted and unique. YAML
// comment lines are ignored.
func workflowTasks(text string) []string {
	const needle = "mise run "
	var tasks []string
	for line := range strings.Lines(text) {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for rest := line; ; {
			_, after, found := strings.Cut(rest, needle)
			if !found {
				break
			}
			rest = strings.TrimLeft(after, " \t")
			end := strings.IndexFunc(rest, func(c rune) bool { return !isTaskChar(c) })
			if end < 0 {
				end = len(rest)
			}
			if end > 0 {
				tasks = append(tasks, rest[:end])
			}
		}
	}
	slices.Sort(tasks)
	return slices.Compact(tasks)
}

// ciDepends is [tasks.ci].depends from the mise config, sorted and unique. It accepts an array of
// strings or a single whitespace-separated string.
func ciDepends(text string) ([]string, error) {
	var doc struct {
		Tasks map[string]map[string]any `toml:"tasks"`
	}
	if _, err := toml.Decode(text, &doc); err != nil {
		return nil, fmt.Errorf("cannot parse %s: %w", miseConfig, err)
	}
	ci, ok := doc.Tasks["ci"]
	if !ok {
		return nil, fmt.Errorf("%s has no [tasks.ci]", miseConfig)
	}
	depends, ok := ci["depends"]
	if !ok {
		return nil, fmt.Errorf("%s [tasks.ci] has no `depends`", miseConfig)
	}
	var tasks []string
	switch v := depends.(type) {
	case string:
		tasks = strings.Fields(v)
	case []any:
		for _, item := range v {
			name, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%s [tasks.ci].depends contains a non-string: %v",
					miseConfig, item)
			}
			tasks = append(tasks, name)
		}
	default:
		return nil, fmt.Errorf("%s [tasks.ci].depends must be an array of task names", miseConfig)
	}
	slices.Sort(tasks)
	return slices.Compact(tasks), nil
}

// evaluate decides the outcome from two sorted, unique task lists. Pure. Empty inputs are an
// error, never a pass.
func evaluate(ci, local []string) (*report.Report, error) {
	if len(ci) == 0 {
		return nil, fmt.Errorf("found no `mise run <task>` steps in %s; refusing to compare an "+
			"empty set", workflow)
	}
	if len(local) == 0 {
		return nil, errors.New(miseConfig + " [tasks.ci].depends is empty; refusing to compare " +
			"an empty set")
	}
	rep := report.New("ci-parity", fmt.Sprintf(
		"%d task(s) run identically by CI and `mise run ci`", len(ci)))
	rep.Push(fmt.Sprintf("task(s) run in %s but missing from [tasks.ci].depends", workflow),
		missing(ci, local),
		fmt.Sprintf("Add each task to `depends` under [tasks.ci] in %s, so `mise run ci` "+
			"locally runs everything CI runs.", miseConfig))
	rep.Push(fmt.Sprintf("task(s) in [tasks.ci].depends that %s never runs", workflow),
		missing(local, ci),
		fmt.Sprintf("Add a `run: mise run <task>` step for each to %s (or remove it from "+
			"[tasks.ci].depends if it is not a gate). CI must run every local gate.", workflow))
	return rep, nil
}

// missing is every element of from that is not in sorted.
func missing(from, sorted []string) []string {
	var out []string
	for _, task := range from {
		if _, found := slices.BinarySearch(sorted, task); !found {
			out = append(out, task)
		}
	}
	return out
}
