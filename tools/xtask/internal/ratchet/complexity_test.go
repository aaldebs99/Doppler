package ratchet

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// sequentialIfs is a function whose cognitive complexity is exactly n: n unnested `if`s, each +1.
func sequentialIfs(name string, n int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "func %s(x int) int {\n", name)
	for i := range n {
		fmt.Fprintf(&b, "\tif x == %d {\n\t\treturn %d\n\t}\n", i, i)
	}
	b.WriteString("\treturn -1\n}\n\n")
	return b.String()
}

func goSource(funcs ...string) string {
	return "package a\n\n" + strings.Join(funcs, "")
}

func TestComplexityExceptions_AreWellFormed(t *testing.T) {
	assertWellFormed(t, "FunctionExceptions", FunctionExceptions)
	assertWellFormed(t, "FileExceptions", FileExceptions)
}

func TestMeasure_UsesGocognitScoresAndGoKeys(t *testing.T) {
	src := `package a

func flat(x int) int {
	switch x {
	case 0:
		return 1
	case 1:
		return 2
	default:
		return 0
	}
}

func nested(a, b bool) int {
	if a {
		if b {
			return 1
		} else {
			return 2
		}
	}
	return 3
}

func logical(a, b, c bool) bool {
	if a && b || c {
		return true
	}
	return false
}

func closure() int {
	f := func(x int) int {
		if x > 0 {
			return x
		}
		return 0
	}
	return f(1)
}

type server struct{}

func (s *server) Run() int { return 0 }

type list[T any] struct{ items []T }

func (l list[T]) Len() int { return len(l.items) }

//gocognit:ignore
func hidden(x int) int {
	if x > 0 {
		return 1
	}
	return 0
}
`
	metrics, err := measure("a.go", []byte(src))
	if err != nil {
		t.Fatalf("measure() error = %v", err)
	}

	got := functionKeys(metrics)

	want := []scored{
		{key: "a.go::flat", value: 1},
		{key: "a.go::nested", value: 4},
		{key: "a.go::logical", value: 3},
		// The closure's `if` is nested one level inside the literal and counts toward closure.
		{key: "a.go::closure", value: 2},
		{key: "a.go::server.Run", value: 0},
		{key: "a.go::list.Len", value: 0},
		// The gocognit directive must not hide a function from the ratchet.
		{key: "a.go::hidden", value: 1},
	}
	if !slices.Equal(got, want) {
		t.Errorf("functionKeys(measure()) =\n%+v\nwant\n%+v", got, want)
	}
}

func TestFunctionKeys_DuplicateNamesGetOrdinals(t *testing.T) {
	src := `package a

func init() {}

func run() {}

func init() {}

type A struct{}

func (A) String() string { return "" }

type B struct{}

func (*B) String() string { return "" }
`
	metrics, err := measure("a.go", []byte(src))
	if err != nil {
		t.Fatalf("measure() error = %v", err)
	}

	var keys []string
	for _, fn := range functionKeys(metrics) {
		keys = append(keys, fn.key)
	}

	want := []string{
		"a.go::init#1", "a.go::run", "a.go::init#2", "a.go::A.String", "a.go::B.String",
	}
	if !slices.Equal(keys, want) {
		t.Errorf("keys = %q, want %q", keys, want)
	}
}

func TestCheckComplexity_FunctionCap(t *testing.T) {
	tr := newTree().add("a.go", goSource(sequentialIfs("big", 26), sequentialIfs("edge", 25)))

	rep, err := checkComplexity(tr.fsys, tr.files, nil, nil, 1)
	if err != nil {
		t.Fatalf("checkComplexity() error = %v", err)
	}

	text := rep.RenderFailure()
	if !strings.Contains(text, "      26 cognitive  a.go::big\n") {
		t.Errorf("failure does not list the 26-point function:\n%s", text)
	}
	if !strings.Contains(text, "Extract pure, unit-testable helpers") {
		t.Errorf("failure lacks the extraction advice:\n%s", text)
	}
	if got := rep.ProblemCount(); got != 1 {
		t.Errorf("ProblemCount() = %d, want 1 (25 is within the cap):\n%s", got, text)
	}
}

func TestCheckComplexity_FileSumCap(t *testing.T) {
	full := func(last int) string {
		var funcs []string
		for i := range 8 {
			funcs = append(funcs, sequentialIfs(fmt.Sprintf("f%d", i), 25))
		}
		return goSource(append(funcs, sequentialIfs("last", last))...)
	}

	t.Run("a sum of 200 passes", func(t *testing.T) {
		tr := newTree().add("a.go", full(0))
		rep, err := checkComplexity(tr.fsys, tr.files, nil, nil, 1)
		if err != nil || !rep.OK() {
			t.Fatalf("want a pass, got err=%v:\n%s", err, rep.RenderFailure())
		}
	})

	t.Run("a sum of 201 across small functions is a file offender", func(t *testing.T) {
		tr := newTree().add("a.go", full(1))

		rep, err := checkComplexity(tr.fsys, tr.files, nil, nil, 1)
		if err != nil {
			t.Fatalf("checkComplexity() error = %v", err)
		}

		text := rep.RenderFailure()
		if !strings.Contains(text, "     201 cognitive  a.go\n") {
			t.Errorf("failure does not list the file sum:\n%s", text)
		}
		if !strings.Contains(text, "sibling") {
			t.Errorf("failure lacks the move-to-a-sibling advice:\n%s", text)
		}
		if got := rep.ProblemCount(); got != 1 {
			t.Errorf("ProblemCount() = %d, want 1 (no function is over 25):\n%s", got, text)
		}
	})
}

func TestCheckComplexity_FrozenFunctionSemantics(t *testing.T) {
	tr := newTree().add("a.go", goSource(sequentialIfs("exact", 30), sequentialIfs("improved", 35)))
	exceptions := []Frozen{
		frozen("a.go::exact", 30),
		frozen("a.go::improved", 40),
		frozen("a.go::deleted", 40),
	}

	rep, err := checkComplexity(tr.fsys, tr.files, exceptions, nil, 1)
	if err != nil {
		t.Fatalf("checkComplexity() error = %v", err)
	}

	text := rep.RenderFailure()
	if got := rep.ProblemCount(); got != 2 {
		t.Errorf("ProblemCount() = %d, want 2 (slack and unknown):\n%s", got, text)
	}
	for _, want := range []string{"(slack)", "(unknown)"} {
		if !strings.Contains(text, want) {
			t.Errorf("failure lacks %q:\n%s", want, text)
		}
	}
}

func TestCheckComplexity_CountsTestFilesAndOnlyGoFiles(t *testing.T) {
	tr := newTree().
		add("a_test.go", goSource(sequentialIfs("big", 26))).
		add("notes.md", "func big() {}\n")

	rep, err := checkComplexity(tr.fsys, tr.files, nil, nil, 1)
	if err != nil {
		t.Fatalf("checkComplexity() error = %v", err)
	}

	if text := rep.RenderFailure(); !strings.Contains(text, "a_test.go::big") {
		t.Errorf("a function in a _test.go file was not measured:\n%s", text)
	}
}

func TestCheckComplexity_UnparsableFileFails(t *testing.T) {
	tr := newTree().padded(1).add("broken.go", "package a\n\nfunc {\n")

	rep, err := checkComplexity(tr.fsys, tr.files, nil, nil, 1)
	if err != nil {
		t.Fatalf("checkComplexity() error = %v", err)
	}

	text := rep.RenderFailure()
	if !strings.Contains(text, "could not parse") || !strings.Contains(text, "broken.go") {
		t.Errorf("want a failure naming broken.go as unparsed, got:\n%s", text)
	}
}

func TestCheckComplexity_BelowMinScannedIsALayoutError(t *testing.T) {
	tr := newTree().padded(2)

	_, err := checkComplexity(tr.fsys, tr.files, nil, nil, 3)

	if err == nil || !strings.Contains(err.Error(), "expected at least 3") {
		t.Errorf("checkComplexity() error = %v, want the vacuous-pass guard", err)
	}
}
