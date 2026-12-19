package ratchet

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
)

// tree is an in-memory repository: a file system plus the listing git would print for it.
type tree struct {
	fsys  fstest.MapFS
	files []string
}

func newTree() *tree {
	return &tree{fsys: fstest.MapFS{}}
}

func (tr *tree) add(path, content string) *tree {
	tr.fsys[path] = &fstest.MapFile{Data: []byte(content)}
	tr.files = append(tr.files, path)
	return tr
}

// padded adds n small, clean Go files so a test clears a scan floor of n.
func (tr *tree) padded(n int) *tree {
	for i := range n {
		tr.add(fmt.Sprintf("pad/f%d.go", i), "package pad\n")
	}
	return tr
}

func linesOf(n int) string {
	return strings.Repeat("x\n", n)
}

func TestLinesExceptions_AreWellFormed(t *testing.T) {
	assertWellFormed(t, "Exceptions", Exceptions)
}

func TestCheckLines_Cap(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines int
		want  string
	}{
		{name: "999 lines pass", lines: 999},
		{name: "1000 lines pass: the cap is inclusive", lines: 1000},
		{name: "1001 lines is an offender", lines: 1001, want: "    1001 lines  big.go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := newTree().add("big.go", linesOf(tc.lines))

			rep, err := checkLines(tr.fsys, tr.files, nil, 1)
			if err != nil {
				t.Fatalf("checkLines() error = %v", err)
			}

			if tc.want == "" {
				if !rep.OK() {
					t.Fatalf("want a pass, got:\n%s", rep.RenderFailure())
				}
				return
			}
			text := rep.RenderFailure()
			if rep.OK() || !strings.Contains(text, tc.want) {
				t.Fatalf("want a failure listing %q, got OK=%v:\n%s", tc.want, rep.OK(), text)
			}
			if !strings.Contains(text, "Extract pure, unit-testable helpers") {
				t.Errorf("failure lacks the extraction advice:\n%s", text)
			}
		})
	}
}

func TestCheckLines_NULByteFailsEvenWhenFrozen(t *testing.T) {
	content := linesOf(6) + "bad\x00byte\n" + linesOf(1193)
	tr := newTree().add("a.go", content)
	exceptions := []Frozen{{Key: "a.go", Value: 1200, Reason: longReason}}

	rep, err := checkLines(tr.fsys, tr.files, exceptions, 1)
	if err != nil {
		t.Fatalf("checkLines() error = %v", err)
	}

	text := rep.RenderFailure()
	if !strings.Contains(text, "line     7  a.go") {
		t.Errorf("failure does not locate the NUL byte:\n%s", text)
	}
	if got := rep.ProblemCount(); got != 1 {
		t.Errorf("ProblemCount() = %d, want 1 (the frozen line count itself is fine):\n%s", got, text)
	}
}

func TestCheckLines_BelowMinScannedIsALayoutError(t *testing.T) {
	tr := newTree().padded(2)

	_, err := checkLines(tr.fsys, tr.files, nil, 3)

	if err == nil || !strings.Contains(err.Error(), "expected at least 3") {
		t.Errorf("checkLines() error = %v, want the vacuous-pass guard", err)
	}
}

func TestCheckLines_GovernsOnlyGoFiles(t *testing.T) {
	tr := newTree().
		add("README.md", linesOf(5000)).
		add("internal/Upper.GO", linesOf(1001)).
		add("a_test.go", linesOf(1001))

	rep, err := checkLines(tr.fsys, tr.files, nil, 2)
	if err != nil {
		t.Fatalf("checkLines() error = %v", err)
	}

	text := rep.RenderFailure()
	for _, want := range []string{"internal/Upper.GO", "a_test.go"} {
		if !strings.Contains(text, want) {
			t.Errorf("failure lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "README.md") {
		t.Errorf("a Markdown file was measured:\n%s", text)
	}
}

func TestCheckLines_UnreadableListedFileIsALayoutError(t *testing.T) {
	tr := newTree().padded(1)

	_, err := checkLines(tr.fsys, append(tr.files, "vanished.go"), nil, 1)

	if err == nil || !strings.Contains(err.Error(), "vanished.go") {
		t.Errorf("checkLines() error = %v, want one naming vanished.go", err)
	}
}

func TestPhysicalLines(t *testing.T) {
	for _, tc := range []struct {
		content string
		want    int
	}{
		{content: "", want: 0},
		{content: "a", want: 1},
		{content: "a\n", want: 1},
		{content: "a\nb", want: 2},
		{content: "\n\n", want: 2},
		{content: "// c\n\nfunc main() {}\n", want: 3},
		{content: "a\r\nb\r\n", want: 2},
	} {
		if got := physicalLines([]byte(tc.content)); got != tc.want {
			t.Errorf("physicalLines(%q) = %d, want %d", tc.content, got, tc.want)
		}
	}
}

func TestNULLine(t *testing.T) {
	for _, tc := range []struct {
		content string
		want    int
	}{
		{content: "clean\ntext\n", want: 0},
		{content: "\x00", want: 1},
		{content: "abc\x00def", want: 1},
		{content: "a\nb\x00", want: 2},
		{content: "a\n\x00", want: 2},
		{content: "a\nb\nc\x00\x00", want: 3},
	} {
		if got := nulLine([]byte(tc.content)); got != tc.want {
			t.Errorf("nulLine(%q) = %d, want %d", tc.content, got, tc.want)
		}
	}
}
