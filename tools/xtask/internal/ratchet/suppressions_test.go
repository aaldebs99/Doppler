package ratchet

import (
	"strings"
	"testing"
)

// The markers are assembled so that this file does not count its own fixtures.
const (
	nolint     = "//" + "nolint"
	nolintSp   = "// " + "nolint"
	lintIgnore = "//" + "lint:ignore"
	nosec      = "#" + "nosec"
)

func TestSuppressionsBaseline_IsWellFormed(t *testing.T) {
	assertWellFormed(t, "Baseline", Baseline)
}

func TestCountSuppressions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    int
	}{
		{name: "clean file", content: "package a\n\nfunc f() {}\n", want: 0},
		{name: "golangci-lint directive", content: "f() " + nolint + ":errcheck // why\n", want: 1},
		{name: "spaced golangci-lint directive", content: "f() " + nolintSp + "\n", want: 1},
		{name: "staticcheck directive", content: lintIgnore + " SA1019 why\nf()\n", want: 1},
		{name: "gosec annotation", content: "f() // " + nosec + " G304 -- why\n", want: 1},
		{
			name:    "every marker in one file",
			content: nolint + "\n" + nolintSp + "\n" + lintIgnore + "\n" + nosec + "\n",
			want:    4,
		},
		{name: "repeats count each time", content: nolint + " " + nolint + "\n", want: 2},
		{
			name:    "a marker inside a string literal still counts",
			content: "msg := \"add " + nolint + " here\"\n",
			want:    1,
		},
		{name: "the bare word is not a marker", content: "// the nolintlint linter\n", want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := countSuppressions([]byte(tc.content)); got != tc.want {
				t.Errorf("countSuppressions(%q) = %d, want %d", tc.content, got, tc.want)
			}
		})
	}
}

func TestCheckSuppressions_NewSuppressionFails(t *testing.T) {
	tr := newTree().
		add("a.go", "f() "+nolint+"\ng() "+nosec+"\n").
		add("b.go", "package b\n").
		add("settings.yml", "# "+nolint+" is banned\n")

	rep, err := checkSuppressions(tr.fsys, tr.files, nil, 2)
	if err != nil {
		t.Fatalf("checkSuppressions() error = %v", err)
	}

	text := rep.RenderFailure()
	if !strings.Contains(text, "       2 suppressions  a.go\n") {
		t.Errorf("failure does not list a.go with 2 suppressions:\n%s", text)
	}
	if strings.Contains(text, "settings.yml") {
		t.Errorf("a non-Go file was counted:\n%s", text)
	}
	if !strings.Contains(text, "Fix the code the linter flagged") {
		t.Errorf("failure lacks the fix-the-code advice:\n%s", text)
	}
}

func TestCheckSuppressions_CleanTreePasses(t *testing.T) {
	tr := newTree().padded(3)

	rep, err := checkSuppressions(tr.fsys, tr.files, nil, 3)

	if err != nil || !rep.OK() {
		t.Fatalf("want a pass, got err=%v:\n%s", err, rep.RenderFailure())
	}
	if want := "3 Go file(s) scanned, 0 suppression(s)"; !strings.Contains(rep.RenderOK(), want) {
		t.Errorf("RenderOK() = %q, want it to contain %q", rep.RenderOK(), want)
	}
}

func TestCheckSuppressions_BaselineSemantics(t *testing.T) {
	tr := newTree().
		add("exact.go", nolint+"\n"+nolint+"\n").
		add("cleaned.go", "package a\n")
	baseline := []Frozen{frozen("exact.go", 2), frozen("cleaned.go", 1)}

	rep, err := checkSuppressions(tr.fsys, tr.files, baseline, 1)
	if err != nil {
		t.Fatalf("checkSuppressions() error = %v", err)
	}

	text := rep.RenderFailure()
	if got := rep.ProblemCount(); got != 1 || !strings.Contains(text, "(stale)") {
		t.Errorf("want exactly one stale entry (cleaned.go), got %d problem(s):\n%s", got, text)
	}
}

func TestCheckSuppressions_BelowMinScannedIsALayoutError(t *testing.T) {
	tr := newTree().padded(2)

	_, err := checkSuppressions(tr.fsys, tr.files, nil, 3)

	if err == nil || !strings.Contains(err.Error(), "expected at least 3") {
		t.Errorf("checkSuppressions() error = %v, want the vacuous-pass guard", err)
	}
}
