// Command doppler keeps Pi-hole v6 replicas in sync with a primary.
package main

import (
	"fmt"
	"io"
	"os"
)

// version is stamped at build time with -ldflags "-X main.version=…"; local builds say "dev".
var version = "dev"

const usage = `usage: doppler <command>

commands:
  version    print the version and exit
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the testable entry point: it dispatches args to a subcommand and returns the process
// exit code (0 success, 2 usage error).
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = io.WriteString(stderr, usage)
		return 2
	}
	switch args[0] {
	case "version":
		_, _ = fmt.Fprintf(stdout, "doppler %s\n", version)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "doppler: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}
