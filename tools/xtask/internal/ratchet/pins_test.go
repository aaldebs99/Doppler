package ratchet

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	goodMise = `[tools]
# go must equal every go directive and ARG GO_VERSION.
go = "1.27.5"
golangci-lint = "2.16.0"
`
	goodRootMod = `module github.com/aaldebs99/doppler

go 1.27.5

require (
	go.yaml.in/yaml/v4 v4.0.0
)
`
	goodXtaskMod = `module github.com/aaldebs99/doppler/tools/xtask

go 1.27.5 // kept in step by ratchet pins

tool github.com/aaldebs99/doppler/tools/xtask
`
	goodDockerfile = `# syntax=docker/dockerfile:1
ARG GO_VERSION=1.27.5
FROM golang:${GO_VERSION} AS build
FROM build AS test
ARG GO_VERSION="1.27.5"
`
)

func pinTree(mise, rootMod, xtaskMod, dockerfile string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, content := range map[string]string{
		".mise/config.toml":  mise,
		"go.mod":             rootMod,
		"tools/xtask/go.mod": xtaskMod,
		"Dockerfile":         dockerfile,
	} {
		if content != "" {
			fsys[name] = &fstest.MapFile{Data: []byte(content)}
		}
	}
	return fsys
}

func TestPins_AllEqualPasses(t *testing.T) {
	rep, err := Pins(pinTree(goodMise, goodRootMod, goodXtaskMod, goodDockerfile))
	if err != nil {
		t.Fatalf("Pins() error = %v", err)
	}

	if !rep.OK() {
		t.Fatalf("want a pass, got:\n%s", rep.RenderFailure())
	}
	if want := "go 1.27.5"; !strings.Contains(rep.RenderOK(), want) {
		t.Errorf("RenderOK() = %q, want it to name %q", rep.RenderOK(), want)
	}
}

func TestPins_EachSingleMismatchNamesBothFiles(t *testing.T) {
	const (
		mise   = ".mise/config.toml [tools].go"
		root   = "go.mod go directive"
		xtask  = "tools/xtask/go.mod go directive"
		docker = "Dockerfile ARG GO_VERSION"
	)
	bump := func(text string) string { return strings.Replace(text, "1.27.5", "1.27.4", 1) }
	for _, tc := range []struct {
		name   string
		fsys   fstest.MapFS
		wrong  string
		others []string
	}{
		{
			name:   "mise",
			fsys:   pinTree(bump(goodMise), goodRootMod, goodXtaskMod, goodDockerfile),
			wrong:  mise,
			others: []string{root, xtask, docker},
		},
		{
			name:   "root go.mod",
			fsys:   pinTree(goodMise, bump(goodRootMod), goodXtaskMod, goodDockerfile),
			wrong:  root,
			others: []string{mise, xtask, docker},
		},
		{
			name:   "xtask go.mod",
			fsys:   pinTree(goodMise, goodRootMod, bump(goodXtaskMod), goodDockerfile),
			wrong:  xtask,
			others: []string{mise, root, docker},
		},
		{
			name:   "Dockerfile",
			fsys:   pinTree(goodMise, goodRootMod, goodXtaskMod, bump(goodDockerfile)),
			wrong:  docker,
			others: []string{mise, root, xtask},
		},
		{
			name: "a later Dockerfile stage",
			fsys: pinTree(goodMise, goodRootMod, goodXtaskMod,
				strings.Replace(goodDockerfile, `"1.27.5"`, `"1.27.4"`, 1)),
			wrong:  docker,
			others: []string{mise, root, xtask},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := Pins(tc.fsys)
			if err != nil {
				t.Fatalf("Pins() error = %v", err)
			}

			text := rep.RenderFailure()
			if rep.OK() || len(rep.Sections) != 1 {
				t.Fatalf("want exactly one failing section, got:\n%s", text)
			}
			if !strings.Contains(text, tc.wrong+" = 1.27.4") {
				t.Errorf("failure does not name the drifted %s:\n%s", tc.wrong, text)
			}
			for _, other := range tc.others {
				if !strings.Contains(text, other+" = 1.27.5") {
					t.Errorf("failure does not name %s for comparison:\n%s", other, text)
				}
			}
		})
	}
}

func TestPins_MissingPinsAreLayoutErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		fsys fstest.MapFS
		want string
	}{
		{
			name: "no Dockerfile",
			fsys: pinTree(goodMise, goodRootMod, goodXtaskMod, ""),
			want: "Dockerfile",
		},
		{
			name: "Dockerfile without ARG GO_VERSION",
			fsys: pinTree(goodMise, goodRootMod, goodXtaskMod, "FROM golang:1.27.5\n"),
			want: "ARG GO_VERSION",
		},
		{
			name: "Dockerfile ARG GO_VERSION without a default",
			fsys: pinTree(goodMise, goodRootMod, goodXtaskMod, "ARG GO_VERSION\nFROM golang\n"),
			want: "ARG GO_VERSION",
		},
		{
			name: "no xtask go.mod",
			fsys: pinTree(goodMise, goodRootMod, "", goodDockerfile),
			want: "tools/xtask/go.mod",
		},
		{
			name: "root go.mod without a go directive",
			fsys: pinTree(goodMise, "module x\n", goodXtaskMod, goodDockerfile),
			want: "go.mod has no `go` directive",
		},
		{
			name: "mise without a go pin",
			fsys: pinTree("[tools]\nlefthook = \"2.3.3\"\n", goodRootMod, goodXtaskMod, goodDockerfile),
			want: "[tools] does not pin go",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Pins(tc.fsys)

			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Pins() error = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestMiseTool(t *testing.T) {
	for _, tc := range []struct {
		name    string
		text    string
		want    string
		wantErr string
	}{
		{name: "string form", text: "[tools]\ngo = \"1.27.5\"\n", want: "1.27.5"},
		{name: "table form", text: "[tools]\ngo = { version = \"1.27.5\" }\n", want: "1.27.5"},
		{name: "no tools table", text: "[env]\nX = \"1\"\n", wantErr: "no [tools] table"},
		{name: "not pinned", text: "[tools]\nnode = \"24\"\n", wantErr: "does not pin go"},
		{name: "array", text: "[tools]\ngo = [\"1\", \"2\"]\n", wantErr: "must be a version string"},
		{name: "no version key", text: "[tools]\ngo = { x = 1 }\n", wantErr: "must be a version"},
		{name: "not TOML", text: "not = = toml", wantErr: "cannot parse"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := miseTool(tc.text, "go")

			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("miseTool() error = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("miseTool() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestGoDirective(t *testing.T) {
	for _, tc := range []struct {
		name    string
		text    string
		want    string
		wantErr string
	}{
		{name: "plain", text: goodRootMod, want: "1.27.5"},
		{name: "trailing comment", text: goodXtaskMod, want: "1.27.5"},
		{
			name: "toolchain line is not the go directive",
			text: "go 1.27.5\ntoolchain go1.28.0\n",
			want: "1.27.5",
		},
		{
			name:    "module paths starting with go are not directives",
			text:    "require go.yaml.in/yaml/v4 v4.0.0\n",
			wantErr: "no `go` directive",
		},
		{name: "commented out", text: "// go 1.20\nmodule x\n", wantErr: "no `go` directive"},
		{name: "twice", text: "go 1.27.5\ngo 1.27.4\n", wantErr: "more than one `go` directive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := goDirective(tc.text, "go.mod")

			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("goDirective() error = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("goDirective() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestDockerArgs(t *testing.T) {
	text := "ARG GO_VERSION=1.27.5\nFROM golang:${GO_VERSION}\n  arg OTHER=\"x\"\n" +
		"  arg GO_VERSION='1.27.4'\nARG GO_VERSION_EXTRA=9\nARG GO_VERSION\n# ARG GO_VERSION=0.0.0\n"

	got, want := dockerArgs(text, "GO_VERSION"), []string{"1.27.5", "1.27.4"}
	if !slices.Equal(got, want) {
		t.Errorf("dockerArgs(GO_VERSION) = %q, want %q", got, want)
	}
	if got := dockerArgs(text, "MISSING"); len(got) != 0 {
		t.Errorf("dockerArgs(MISSING) = %q, want none", got)
	}
}
