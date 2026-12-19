package ratchet

import (
	"fmt"
	"io/fs"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/aaldebs99/doppler/tools/xtask/internal/repo"
	"github.com/aaldebs99/doppler/tools/xtask/internal/report"
)

// `ratchet pins`: every copy of the Go toolchain pin must agree.
//
// The version is written down in more than one place because different tools read different
// files. Nothing but this gate stops the copies drifting apart, and a drift is invisible until the
// one environment reading the stale copy (the image build, a contributor without mise) breaks:
//
//	.mise/config.toml [tools].go == go.mod go == tools/xtask/go.mod go == Dockerfile ARG GO_VERSION
//
// There is no exception list: it is an equality check. A missing file or key is a layout error
// (exit 2), never a pass.

const (
	pinMise       = ".mise/config.toml"
	pinRootMod    = "go.mod"
	pinXtaskMod   = "tools/xtask/go.mod"
	pinDockerfile = "Dockerfile"
)

// goPins is every copy of the Go version, as found.
type goPins struct {
	mise     string
	rootMod  string
	xtaskMod string
	// docker holds one value per `ARG GO_VERSION=` (one per stage that declares it).
	docker []string
}

// Pins runs `ratchet pins` against the pin-bearing files of fsys.
func Pins(fsys fs.FS) (*report.Report, error) {
	pins, err := collectPins(fsys)
	if err != nil {
		return nil, err
	}
	return evaluatePins(pins), nil
}

func collectPins(fsys fs.FS) (goPins, error) {
	texts := make(map[string]string, 4)
	for _, name := range []string{pinMise, pinRootMod, pinXtaskMod, pinDockerfile} {
		text, err := repo.Read(fsys, name)
		if err != nil {
			return goPins{}, err
		}
		texts[name] = text
	}
	var (
		pins goPins
		err  error
	)
	if pins.mise, err = miseTool(texts[pinMise], "go"); err != nil {
		return goPins{}, err
	}
	if pins.rootMod, err = goDirective(texts[pinRootMod], pinRootMod); err != nil {
		return goPins{}, err
	}
	if pins.xtaskMod, err = goDirective(texts[pinXtaskMod], pinXtaskMod); err != nil {
		return goPins{}, err
	}
	if pins.docker = dockerArgs(texts[pinDockerfile], "GO_VERSION"); len(pins.docker) == 0 {
		return goPins{}, fmt.Errorf("%s has no `ARG GO_VERSION=<version>`", pinDockerfile)
	}
	return pins, nil
}

func evaluatePins(pins goPins) *report.Report {
	type location struct{ place, value string }
	locations := []location{
		{pinMise + " [tools].go", pins.mise},
		{pinRootMod + " go directive", pins.rootMod},
		{pinXtaskMod + " go directive", pins.xtaskMod},
	}
	for _, value := range pins.docker {
		locations = append(locations, location{pinDockerfile + " ARG GO_VERSION", value})
	}
	// Every location is listed when any disagrees: which copy is "right" is the reader's call.
	var items []string
	for _, loc := range locations {
		if loc.value != pins.mise {
			for _, all := range locations {
				items = append(items, all.place+" = "+all.value)
			}
			break
		}
	}
	rep := report.New("ratchet pins", fmt.Sprintf(
		"go %s agrees everywhere (%s, %s, %s, %s)",
		pins.mise, pinMise, pinRootMod, pinXtaskMod, pinDockerfile))
	rep.Push("go pin(s) disagree", items,
		"Set every location above to the same Go version in one commit: mise installs from "+
			".mise/config.toml, the go command reads each go.mod's go directive, and the image "+
			"build reads the Dockerfile.")
	return rep
}

// miseTool is [tools].<name> from a mise config: either `name = "1.2.3"` or
// `name = { version = "1.2.3" }`.
func miseTool(text, name string) (string, error) {
	var doc struct {
		Tools map[string]any `toml:"tools"`
	}
	if _, err := toml.Decode(text, &doc); err != nil {
		return "", fmt.Errorf("cannot parse %s: %w", pinMise, err)
	}
	if doc.Tools == nil {
		return "", fmt.Errorf("%s has no [tools] table", pinMise)
	}
	value, ok := doc.Tools[name]
	if !ok {
		return "", fmt.Errorf("%s [tools] does not pin %s", pinMise, name)
	}
	switch v := value.(type) {
	case string:
		return v, nil
	case map[string]any:
		if version, ok := v["version"].(string); ok {
			return version, nil
		}
	}
	return "", fmt.Errorf("%s [tools].%s must be a version string or a table with "+
		"`version = \"...\"`", pinMise, name)
}

// goDirective is the version of the single `go` directive of a go.mod file.
func goDirective(text, file string) (string, error) {
	var versions []string
	for line := range strings.Lines(text) {
		code, _, _ := strings.Cut(line, "//")
		if fields := strings.Fields(code); len(fields) == 2 && fields[0] == "go" {
			versions = append(versions, fields[1])
		}
	}
	switch len(versions) {
	case 0:
		return "", fmt.Errorf("%s has no `go` directive", file)
	case 1:
		return versions[0], nil
	default:
		return "", fmt.Errorf("%s has more than one `go` directive: %s", file,
			strings.Join(versions, ", "))
	}
}

// dockerArgs is every default value of `ARG <name>=<value>` in a Dockerfile, in order.
func dockerArgs(text, name string) []string {
	var values []string
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if len(line) < 4 || !strings.EqualFold(line[:4], "ARG ") {
			continue
		}
		arg, value, ok := strings.Cut(strings.TrimSpace(line[4:]), "=")
		if ok && strings.TrimSpace(arg) == name {
			values = append(values, unquote(strings.TrimSpace(value)))
		}
	}
	return values
}

func unquote(value string) string {
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		return value[1 : len(value)-1]
	}
	return value
}
