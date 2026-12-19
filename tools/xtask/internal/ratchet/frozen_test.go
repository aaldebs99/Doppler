package ratchet

import (
	"slices"
	"strings"
	"testing"

	"github.com/aaldebs99/doppler/tools/xtask/internal/report"
)

const longReason = "a reason that is comfortably long enough"

func frozen(key string, value int) Frozen {
	return Frozen{Key: key, Value: value, Reason: longReason}
}

// assertWellFormed fails when a shipped exception list has an entry the policy would reject on
// its own: a duplicate key or a reason too short to justify anything.
func assertWellFormed(t *testing.T, name string, list []Frozen) {
	t.Helper()
	for _, finding := range Evaluate(0, nil, list) {
		if finding.Kind == Duplicate || finding.Kind == Unjustified {
			t.Errorf("%s: %s entry %q", name, finding.Kind, finding.Key)
		}
	}
}

func TestEvaluate_EachKind(t *testing.T) {
	const limit = 100
	for _, tc := range []struct {
		name     string
		measured map[string]int
		frozen   []Frozen
		want     []Finding
	}{
		{
			name:     "under the cap and not frozen passes",
			measured: map[string]int{"ok.go": 10},
		},
		{
			name:     "exactly at the cap passes: the cap is inclusive",
			measured: map[string]int{"edge.go": limit},
		},
		{
			name:     "over the cap and exactly at the frozen value passes",
			measured: map[string]int{"exact.go": 150},
			frozen:   []Frozen{frozen("exact.go", 150)},
		},
		{
			name:     "over the cap and not frozen is an offender",
			measured: map[string]int{"new.go": limit + 1},
			want:     []Finding{{Key: "new.go", Kind: Offender, Measured: limit + 1}},
		},
		{
			name:     "frozen and grown is a regression",
			measured: map[string]int{"grew.go": 130},
			frozen:   []Frozen{frozen("grew.go", 125)},
			want:     []Finding{{Key: "grew.go", Kind: Regression, Measured: 130, Frozen: 125}},
		},
		{
			name:     "frozen and shrunk but still over the cap is slack",
			measured: map[string]int{"shrank.go": 110},
			frozen:   []Frozen{frozen("shrank.go", 115)},
			want:     []Finding{{Key: "shrank.go", Kind: Slack, Measured: 110, Frozen: 115}},
		},
		{
			name:     "frozen but under the cap is stale",
			measured: map[string]int{"fixed.go": 90},
			frozen:   []Frozen{frozen("fixed.go", 140)},
			want:     []Finding{{Key: "fixed.go", Kind: Stale, Measured: 90, Frozen: 140}},
		},
		{
			name:     "frozen and exactly at the cap is stale",
			measured: map[string]int{"edge.go": limit},
			frozen:   []Frozen{frozen("edge.go", limit)},
			want:     []Finding{{Key: "edge.go", Kind: Stale, Measured: limit, Frozen: limit}},
		},
		{
			name:     "frozen key that matches no measurement is unknown",
			measured: map[string]int{"other.go": 1},
			frozen:   []Frozen{frozen("gone.go", 200)},
			want:     []Finding{{Key: "gone.go", Kind: Unknown, Frozen: 200}},
		},
		{
			name:     "the same key frozen twice is a duplicate",
			measured: map[string]int{"twice.go": 150},
			frozen:   []Frozen{frozen("twice.go", 150), frozen("twice.go", 150)},
			want:     []Finding{{Key: "twice.go", Kind: Duplicate, Frozen: 150}},
		},
		{
			name:     "a reason of 20 characters or fewer is unjustified",
			measured: map[string]int{"lazy.go": 150},
			frozen:   []Frozen{{Key: "lazy.go", Value: 150, Reason: "  12345678901234567890  "}},
			want:     []Finding{{Key: "lazy.go", Kind: Unjustified, Frozen: 150}},
		},
		{
			name:     "reason length counts characters, not bytes",
			measured: map[string]int{"accents.go": 150},
			frozen:   []Frozen{{Key: "accents.go", Value: 150, Reason: strings.Repeat("é", 20)}},
			want:     []Finding{{Key: "accents.go", Kind: Unjustified, Frozen: 150}},
		},
		{
			name:     "a reason of 21 characters is justified",
			measured: map[string]int{"fine.go": 150},
			frozen:   []Frozen{{Key: "fine.go", Value: 150, Reason: "123456789012345678901"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Evaluate(limit, tc.measured, tc.frozen)

			if !slices.Equal(got, tc.want) {
				t.Errorf("Evaluate() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestEvaluate_ZeroCapMakesAnyOccurrenceAnOffender(t *testing.T) {
	got := Evaluate(0, map[string]int{"one.go": 1, "none.go": 0}, nil)

	if want := []Finding{{Key: "one.go", Kind: Offender, Measured: 1}}; !slices.Equal(got, want) {
		t.Errorf("Evaluate() = %+v, want %+v", got, want)
	}
}

func TestEvaluate_OrdersByKindThenWorstFirst(t *testing.T) {
	measured := map[string]int{
		"b.go": 200, "a.go": 200, "c.go": 300, "fixed.go": 50, "grew.go": 160, "worse.go": 190,
	}
	list := []Frozen{frozen("fixed.go", 120), frozen("grew.go", 150), frozen("worse.go", 150)}

	got := Evaluate(100, measured, list)

	want := []Finding{
		{Key: "c.go", Kind: Offender, Measured: 300},
		{Key: "a.go", Kind: Offender, Measured: 200},
		{Key: "b.go", Kind: Offender, Measured: 200},
		{Key: "worse.go", Kind: Regression, Measured: 190, Frozen: 150},
		{Key: "grew.go", Kind: Regression, Measured: 160, Frozen: 150},
		{Key: "fixed.go", Kind: Stale, Measured: 50, Frozen: 120},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Evaluate() =\n%+v\nwant\n%+v", got, want)
	}
}

func TestFindingKind_String(t *testing.T) {
	want := []string{
		"offender", "regression", "slack", "stale", "unknown", "duplicate", "unjustified",
	}
	kinds := []FindingKind{Offender, Regression, Slack, Stale, Unknown, Duplicate, Unjustified}
	for i, kind := range kinds {
		if got := kind.String(); got != want[i] {
			t.Errorf("FindingKind(%d).String() = %q, want %q", int(kind), got, want[i])
		}
	}
}

func TestRender_EveryKindGetsAnActionableSection(t *testing.T) {
	measured := map[string]int{"new.go": 120, "grew.go": 130, "shrank.go": 110, "fixed.go": 90}
	list := []Frozen{
		frozen("grew.go", 125),
		frozen("shrank.go", 115),
		frozen("fixed.go", 140),
		frozen("gone.go", 200),
		frozen("gone.go", 200),
		{Key: "lazy.go", Value: 1, Reason: "because"},
	}
	words := wording{
		offenderHeading: "file(s) over the cap",
		unit:            "lines",
		list:            "Exceptions",
		file:            "tools/xtask/internal/ratchet/lines.go",
		fix:             "Extract pure helpers.",
	}
	rep := report.New("ratchet demo", "4 files")

	render(Evaluate(100, measured, list), words, rep)

	text := rep.RenderFailure()
	for _, want := range []string{
		"1 file(s) over the cap:\n     120 lines  new.go\n",
		"Extract pure helpers.",
		"(regression):\n     130 lines  grew.go  (frozen at 125)\n",
		"(slack):\n     110 lines  shrank.go  (frozen at 115)\n",
		"update the frozen number in Exceptions",
		"(stale):\n      90 lines  fixed.go\n",
		"(unknown):\n  gone.go\n  lazy.go\n",
		"frozen more than once:\n  gone.go\n",
		"without a real reason:\n  lazy.go\n",
		"tools/xtask/internal/ratchet/lines.go",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("rendered failure lacks %q:\n%s", want, text)
		}
	}
	if got := rep.ProblemCount(); got != 8 {
		t.Errorf("ProblemCount() = %d, want 8:\n%s", got, text)
	}
}
