package report

import (
	"strings"
	"testing"
)

func TestPush_DropsEmptySectionsSoTheReportPasses(t *testing.T) {
	rep := New("demo", "3 files")

	rep.Push("nothing", nil, "n/a")

	if !rep.OK() {
		t.Fatalf("OK() = false after pushing an empty section: %+v", rep.Sections)
	}
	if got, want := rep.RenderOK(), "xtask demo: ok — 3 files\n"; got != want {
		t.Errorf("RenderOK() = %q, want %q", got, want)
	}
}

func TestRenderFailure_ListsItemsAdviceAndVerdict(t *testing.T) {
	rep := New("demo", "3 files")

	rep.Push("thing(s) broke", []string{"a", "b"}, "fix it\nthen rerun")
	rep.Push("other thing(s) broke", []string{"c"}, "fix that too")

	if rep.OK() {
		t.Fatal("OK() = true with a non-empty section")
	}
	if got := rep.ProblemCount(); got != 3 {
		t.Errorf("ProblemCount() = %d, want 3", got)
	}
	text := rep.RenderFailure()
	for _, want := range []string{
		"2 thing(s) broke:\n  a\n  b\n\n  → fix it\n  → then rerun\n\n",
		"1 other thing(s) broke:\n  c\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("RenderFailure() lacks %q:\n%s", want, text)
		}
	}
	if want := "xtask demo: FAILED — 3 problem(s)\n"; !strings.HasSuffix(text, want) {
		t.Errorf("RenderFailure() does not end with the verdict %q:\n%s", want, text)
	}
	if strings.Contains(text, "3 files") {
		t.Errorf("the success summary leaked into the failure listing:\n%s", text)
	}
}
