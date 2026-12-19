// Command xtask runs the repository gates that are easier to express in Go than in shell: the
// forward-only ratchets and CI parity. It is its own module and never imports Doppler, so the
// gates build in seconds and run before anything else compiles.
//
// Exit codes: 0 the gate passed, 1 the gate found violations, 2 the gate could not run (missing
// file, unparsable config, git failure, bad arguments). A 2 is never a pass.
//
// Success summaries go to stdout; failure listings and errors to stderr.
package main

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/aaldebs99/doppler/tools/xtask/internal/parity"
	"github.com/aaldebs99/doppler/tools/xtask/internal/ratchet"
	"github.com/aaldebs99/doppler/tools/xtask/internal/repo"
	"github.com/aaldebs99/doppler/tools/xtask/internal/report"
)

const usage = `usage: xtask <command>

commands:
  ratchet lines          1000-line cap per Go file, plus a NUL-byte check
  ratchet complexity     cognitive complexity (gocognit): 25 per function, 200 summed per file
  ratchet suppressions   lint-suppression markers may only decrease
  ratchet pins           the Go version must agree across every file that repeats it
  ci-parity              ci.yml and [tasks.ci].depends must run the same tasks
`

// gate runs one check against the repository rooted at root.
type gate func(ctx context.Context, root string) (*report.Report, error)

// listed adapts a gate over the git listing of the repository.
func listed(check func(fs.FS, []string) (*report.Report, error)) gate {
	return func(ctx context.Context, root string) (*report.Report, error) {
		files, err := repo.ListFiles(ctx, root)
		if err != nil {
			return nil, err
		}
		return check(os.DirFS(root), files)
	}
}

// fixed adapts a gate over a fixed set of well-known files.
func fixed(check func(fs.FS) (*report.Report, error)) gate {
	return func(_ context.Context, root string) (*report.Report, error) {
		return check(os.DirFS(root))
	}
}

var gates = map[string]gate{
	"ratchet lines":        listed(ratchet.Lines),
	"ratchet complexity":   listed(ratchet.Complexity),
	"ratchet suppressions": listed(ratchet.Suppressions),
	"ratchet pins":         fixed(ratchet.Pins),
	"ci-parity":            fixed(parity.Check),
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

// run is the testable entry point: it dispatches args to a gate and returns the exit code.
// Arguments are validated before the repository is touched.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	command := strings.Join(args, " ")
	if command == "help" || command == "-h" || command == "--help" {
		_, _ = io.WriteString(stdout, usage)
		return 0
	}
	check, ok := gates[command]
	if !ok {
		if command != "" {
			_, _ = fmt.Fprintf(stderr, "xtask: unknown command %q\n\n", command)
		}
		_, _ = io.WriteString(stderr, usage)
		return 2
	}
	root, err := repo.Root(ctx)
	if err != nil {
		return emit(nil, err, stdout, stderr)
	}
	rep, err := check(ctx, root)
	return emit(rep, err, stdout, stderr)
}

// emit writes the outcome to the right stream and maps it to an exit code.
func emit(rep *report.Report, err error, stdout, stderr io.Writer) int {
	switch {
	case err != nil:
		_, _ = fmt.Fprintf(stderr, "xtask: error: %v\n", err)
		return 2
	case rep.OK():
		_, _ = io.WriteString(stdout, rep.RenderOK())
		return 0
	default:
		_, _ = io.WriteString(stderr, rep.RenderFailure())
		return 1
	}
}
