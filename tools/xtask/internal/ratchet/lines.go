package ratchet

import (
	"bytes"
	"fmt"
	"io/fs"

	"github.com/aaldebs99/doppler/tools/xtask/internal/repo"
	"github.com/aaldebs99/doppler/tools/xtask/internal/report"
)

// `ratchet lines`: no Go file may exceed MaxLines physical lines.
//
// Length is not quality, but it is a proxy for how much has to be held in the head at once to
// change a file safely. The cap is a forcing function for extraction toward pure, unit-testable
// helpers.
//
// Physical lines: comments and blank lines count. A counter with no comment-scrubbing states
// cannot have a state bug that quietly under-counts.
//
// The same scan fails any Go file containing a NUL byte: git then treats it as binary, and it
// silently drops out of every diff and review. That is never exceptable.

// MaxLines is the hard cap on physical lines per Go file. Inclusive.
const MaxLines = 1000

// MinScanned is the vacuous-pass guard shared by lines, complexity and suppressions, which all
// govern the same set: every listed .go file. A scan that finds fewer is a broken scan (wrong root,
// broken git listing), not a clean tree, and fails as a layout error. Keep it below the real count
// but close enough that losing a whole module would trip it; raise it as the repo grows.
const MinScanned = 10

// Exceptions are the Go files permitted over MaxLines, frozen at their current line count.
//
// SHIPS EMPTY and should stay that way. To add an entry (only when extraction is genuinely wrong):
// {Key: "repo/relative/path.go", Value: <exact current line count>, Reason: "<why, and what would
// remove it; more than 20 characters>"}. When the file shrinks, lower Value in the same commit;
// when it drops under the cap, delete the entry. The gate fails on either being forgotten.
var Exceptions []Frozen

var linesWording = wording{
	offenderHeading: fmt.Sprintf("Go file(s) over the %d-line cap", MaxLines),
	unit:            "lines",
	list:            "Exceptions",
	file:            "tools/xtask/internal/ratchet/lines.go",
	fix: "Extract pure, unit-testable helpers (or split the file into siblings) rather than " +
		"adding an exception.",
}

// source is one governed file and its content.
type source struct {
	path    string
	content []byte
}

// goSources reads every listed .go file: the set lines, complexity and suppressions govern. An
// unreadable listed file is an error, not a skip, and so is a set smaller than minScanned.
func goSources(fsys fs.FS, files []string, minScanned int) ([]source, error) {
	var sources []source
	for _, path := range files {
		if repo.Extension(path) != "go" {
			continue
		}
		content, err := fs.ReadFile(fsys, path)
		if err != nil {
			return nil, fmt.Errorf("cannot read %s: %w", path, err)
		}
		sources = append(sources, source{path: path, content: content})
	}
	if len(sources) < minScanned {
		return nil, fmt.Errorf("scanned %d Go file(s), expected at least %d (vacuous-pass guard): "+
			"check that `git ls-files` works from the repo root and that Go files are not ignored; "+
			"if files were genuinely removed, lower MinScanned in %s in the same commit",
			len(sources), minScanned, linesWording.file)
	}
	return sources, nil
}

// Lines runs `ratchet lines` over the listed files of fsys.
func Lines(fsys fs.FS, files []string) (*report.Report, error) {
	return checkLines(fsys, files, Exceptions, MinScanned)
}

func checkLines(
	fsys fs.FS, files []string, exceptions []Frozen, minScanned int,
) (*report.Report, error) {
	sources, err := goSources(fsys, files, minScanned)
	if err != nil {
		return nil, err
	}
	rep := report.New("ratchet lines", fmt.Sprintf(
		"%d Go file(s) scanned, none over the %d-line cap", len(sources), MaxLines))
	measured := make(map[string]int, len(sources))
	var nuls []string
	for _, src := range sources {
		measured[src.path] = physicalLines(src.content)
		if line := nulLine(src.content); line > 0 {
			nuls = append(nuls, fmt.Sprintf("line %5d  %s", line, src.path))
		}
	}
	rep.Push("Go file(s) contain a NUL byte, so git treats them as binary", nuls,
		"The file still compiles, but `git diff` and pull requests show no patch, so it cannot be "+
			"reviewed. Remove the byte (use an escape such as \\x00 in string literals). There is "+
			"no exception for this.")
	render(Evaluate(MaxLines, measured, exceptions), linesWording, rep)
	return rep, nil
}

// physicalLines counts lines the way an editor numbers them: a final line without a trailing
// newline still counts, a trailing newline does not open another one.
func physicalLines(content []byte) int {
	n := bytes.Count(content, []byte("\n"))
	if len(content) > 0 && content[len(content)-1] != '\n' {
		n++
	}
	return n
}

// nulLine is the 1-based line of the first NUL byte in content, or 0 when there is none.
func nulLine(content []byte) int {
	at := bytes.IndexByte(content, 0)
	if at < 0 {
		return 0
	}
	return bytes.Count(content[:at], []byte("\n")) + 1
}
