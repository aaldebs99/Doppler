package parity

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestWorkflowTasks(t *testing.T) {
	text := `jobs:
  a:
    steps:
      - run: mise run lint:go
#     - run: mise run commented:out
      # - run: mise run indented:comment
      - run: |
          mise run test:go && mise run   check:tidy
      - run: mise run ratchet:pins # trailing comment
      - run: mise run
      - run: mise run ci_parity-2
      - run: mise run lint:go
`

	got := workflowTasks(text)

	want := []string{"check:tidy", "ci_parity-2", "lint:go", "ratchet:pins", "test:go"}
	if !slices.Equal(got, want) {
		t.Errorf("workflowTasks() = %q, want %q", got, want)
	}
}

func TestCIDepends(t *testing.T) {
	for _, tc := range []struct {
		name    string
		text    string
		want    []string
		wantErr string
	}{
		{
			name: "array",
			text: "[tasks.ci]\ndepends = [\"lint:go\", \"fmt:check\"]\n",
			want: []string{"fmt:check", "lint:go"},
		},
		{
			name: "whitespace-separated string",
			text: "[tasks.ci]\ndepends = \"b  a\"\n",
			want: []string{"a", "b"},
		},
		{
			name: "other tasks with quoted names do not interfere",
			text: "[tasks.\"ci:parity\"]\nrun = \"x\"\n\n[tasks.ci]\ndepends = [\"ci:parity\"]\n",
			want: []string{"ci:parity"},
		},
		{name: "no ci task", text: "[tasks.other]\nrun = \"x\"\n", wantErr: "no [tasks.ci]"},
		{name: "no depends", text: "[tasks.ci]\nrun = \"x\"\n", wantErr: "has no `depends`"},
		{name: "non-string entry", text: "[tasks.ci]\ndepends = [1]\n", wantErr: "non-string"},
		{name: "wrong type", text: "[tasks.ci]\ndepends = 1\n", wantErr: "must be an array"},
		{name: "not TOML", text: "not = = toml", wantErr: "cannot parse"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ciDepends(tc.text)

			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("ciDepends() error = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("ciDepends() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func tree(workflow, mise string) fstest.MapFS {
	fsys := fstest.MapFS{}
	if workflow != "" {
		fsys[".github/workflows/ci.yml"] = &fstest.MapFile{Data: []byte(workflow)}
	}
	if mise != "" {
		fsys[".mise/config.toml"] = &fstest.MapFile{Data: []byte(mise)}
	}
	return fsys
}

const ciMise = "[tasks.ci]\ndepends = [\"lint:go\", \"test:go\"]\n"

func TestCheck_EqualSetsPassAndCommentLinesAreIgnored(t *testing.T) {
	workflow := "steps:\n" +
		"  - run: mise run test:go\n" +
		"  # - run: mise run gone\n" +
		"  - run: mise run lint:go\n"
	fsys := tree(workflow, ciMise)

	rep, err := Check(fsys)

	if err != nil || !rep.OK() {
		t.Fatalf("want a pass, got err=%v:\n%s", err, rep.RenderFailure())
	}
	if want := "2 task(s) run identically"; !strings.Contains(rep.RenderOK(), want) {
		t.Errorf("RenderOK() = %q, want it to contain %q", rep.RenderOK(), want)
	}
}

func TestCheck_DriftInEitherDirectionFails(t *testing.T) {
	for _, tc := range []struct {
		name     string
		workflow string
		want     []string
	}{
		{
			name:     "a task only CI runs",
			workflow: "- run: mise run lint:go\n- run: mise run test:go\n- run: mise run ci-only\n",
			want:     []string{"missing from [tasks.ci].depends:\n  ci-only\n"},
		},
		{
			name:     "a task only mise ci runs",
			workflow: "- run: mise run lint:go\n",
			want:     []string{"never runs:\n  test:go\n"},
		},
		{
			name:     "both directions at once",
			workflow: "- run: mise run lint:go\n- run: mise run ci-only\n",
			want: []string{
				"missing from [tasks.ci].depends:\n  ci-only\n",
				"never runs:\n  test:go\n",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := Check(tree(tc.workflow, ciMise))
			if err != nil {
				t.Fatalf("Check() error = %v", err)
			}

			text := rep.RenderFailure()
			if len(rep.Sections) != len(tc.want) {
				t.Errorf("got %d section(s), want %d:\n%s", len(rep.Sections), len(tc.want), text)
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("failure lacks %q:\n%s", want, text)
				}
			}
		})
	}
}

func TestCheck_EmptyOrMissingInputsAreLayoutErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fsys    fstest.MapFS
		wantErr string
	}{
		{
			name:    "no mise run steps in the workflow",
			fsys:    tree("# - run: mise run lint:go\nsteps: []\n", ciMise),
			wantErr: "found no `mise run <task>` steps",
		},
		{
			name:    "empty depends",
			fsys:    tree("- run: mise run lint:go\n", "[tasks.ci]\ndepends = []\n"),
			wantErr: "[tasks.ci].depends is empty",
		},
		{name: "no workflow file", fsys: tree("", ciMise), wantErr: ".github/workflows/ci.yml"},
		{
			name:    "no mise config",
			fsys:    tree("- run: mise run lint:go\n", ""),
			wantErr: ".mise/config.toml",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Check(tc.fsys)

			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("Check() error = %v, want one containing %q", err, tc.wantErr)
			}
		})
	}
}
