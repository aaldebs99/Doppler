// Package report is the one output shape every xtask gate produces.
//
// A gate collects (I/O), evaluates (pure), and returns a Report; main turns it into text and an
// exit code. Keeping rendering here means every gate explains its failures the same way: a heading
// per failure category, the offending items, and a paragraph telling the developer exactly what to
// do next.
package report

import (
	"fmt"
	"strings"
)

// Section is one failure category inside a Report, e.g. "new offenders" or "stale exceptions".
type Section struct {
	// Heading says what went wrong, without the count (the renderer adds it).
	Heading string
	// Items are the offending items, one per line, already formatted.
	Items []string
	// Advice says what the developer should do about it. Actionable, not descriptive.
	Advice string
}

// Report is the outcome of one gate: a summary for the passing case and zero or more failure
// sections.
type Report struct {
	// Gate is the gate's name as the developer typed it, e.g. "ratchet lines".
	Gate string
	// Summary is printed on success only: what was checked, so a pass is not silent about its
	// scope. Summaries assert success ("none over the cap"), so the failure verdict omits them.
	Summary string
	// Sections are the failure categories. Empty means the gate passed.
	Sections []Section
}

// New starts a passing report for gate.
func New(gate, summary string) *Report {
	return &Report{Gate: gate, Summary: summary}
}

// Push adds a section only when it has items, so callers can push every category unconditionally.
func (r *Report) Push(heading string, items []string, advice string) {
	if len(items) == 0 {
		return
	}
	r.Sections = append(r.Sections, Section{Heading: heading, Items: items, Advice: advice})
}

// OK reports whether the gate passed.
func (r *Report) OK() bool {
	return len(r.Sections) == 0
}

// ProblemCount is the number of failing items across all sections.
func (r *Report) ProblemCount() int {
	n := 0
	for _, section := range r.Sections {
		n += len(section.Items)
	}
	return n
}

// RenderOK is the success line, for stdout.
func (r *Report) RenderOK() string {
	return fmt.Sprintf("xtask %s: ok — %s\n", r.Gate, r.Summary)
}

// RenderFailure is the full failure listing, for stderr. It ends with a one-line verdict so the
// last line of a CI log says what failed.
func (r *Report) RenderFailure() string {
	var b strings.Builder
	for _, section := range r.Sections {
		fmt.Fprintf(&b, "%d %s:\n", len(section.Items), section.Heading)
		for _, item := range section.Items {
			fmt.Fprintf(&b, "  %s\n", item)
		}
		b.WriteString("\n")
		for line := range strings.Lines(section.Advice) {
			fmt.Fprintf(&b, "  → %s\n", strings.TrimSuffix(line, "\n"))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "xtask %s: FAILED — %d problem(s)\n", r.Gate, r.ProblemCount())
	return b.String()
}
