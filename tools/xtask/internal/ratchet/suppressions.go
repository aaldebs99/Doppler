package ratchet

import (
	"bytes"
	"fmt"
	"io/fs"

	"github.com/aaldebs99/doppler/tools/xtask/internal/report"
)

// `ratchet suppressions`: the number of lint-suppression escape hatches per Go file may only fall.
//
// Every suppression is a place a linter stopped protecting the code. The cap is zero; a file that
// legitimately needs some is frozen in Baseline at its exact count, with a reason.
//
// Counting is a plain substring match, deliberately conservative: a marker inside a string literal
// or a block comment counts too. A counter that understood Go syntax could have a bug that quietly
// under-counts; this one cannot.
//
// NOTE: the markers below are assembled by concatenation so this file does not count its own
// pattern table. Keep it that way if you edit them.

// suppressionMarkers are the escape hatches counted in every Go file: golangci-lint's directive
// (with and without the space golangci-lint itself rejects), staticcheck's line directive, and
// gosec's annotation. None is a substring of another, so nothing is counted twice.
var suppressionMarkers = [][]byte{
	[]byte("//" + "nolint"),
	[]byte("// " + "nolint"),
	[]byte("//" + "lint:ignore"),
	[]byte("#" + "nosec"),
}

// Baseline are the Go files permitted to carry suppressions, frozen at their exact current count.
//
// SHIPS EMPTY. To add one: {Key: "repo/relative/path.go", Value: <exact count>, Reason: "<why the
// linter is wrong here; more than 20 characters>"}. Prefer reconfiguring the linter in
// .golangci.yml, for everyone and with a comment, over a suppression. Removing a suppression means
// lowering Value in the same commit (or deleting the entry at 0).
var Baseline []Frozen

var suppressionsWording = wording{
	offenderHeading: "Go file(s) with new lint suppressions",
	unit:            "suppressions",
	list:            "Baseline",
	file:            "tools/xtask/internal/ratchet/suppressions.go",
	fix: "Fix the code the linter flagged instead of silencing it. If the linter is wrong, " +
		"reconfigure it in .golangci.yml for everyone, with a comment saying why.",
}

// countSuppressions counts every non-overlapping occurrence of every marker. Pure.
func countSuppressions(content []byte) int {
	n := 0
	for _, marker := range suppressionMarkers {
		n += bytes.Count(content, marker)
	}
	return n
}

// Suppressions runs `ratchet suppressions` over the listed files of fsys.
func Suppressions(fsys fs.FS, files []string) (*report.Report, error) {
	return checkSuppressions(fsys, files, Baseline, MinScanned)
}

func checkSuppressions(
	fsys fs.FS, files []string, baseline []Frozen, minScanned int,
) (*report.Report, error) {
	sources, err := goSources(fsys, files, minScanned)
	if err != nil {
		return nil, err
	}
	measured := make(map[string]int, len(sources))
	total := 0
	for _, src := range sources {
		measured[src.path] = countSuppressions(src.content)
		total += measured[src.path]
	}
	rep := report.New("ratchet suppressions", fmt.Sprintf(
		"%d Go file(s) scanned, %d suppression(s), all within the baseline", len(sources), total))
	render(Evaluate(0, measured, baseline), suppressionsWording, rep)
	return rep, nil
}
