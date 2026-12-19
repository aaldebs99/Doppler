// Command doppler keeps Pi-hole v6 replicas in sync with a primary.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/aaldebs99/doppler/internal/config"
)

// version is stamped at build time with -ldflags "-X main.version=…". An unstamped build says
// "dev", unless Go recorded a module version for it (see resolveVersion).
var version = "dev"

// resolveVersion is the version `doppler version` prints: the stamp, or for an unstamped build
// (go install, a plain go build in a git checkout) the module version Go recorded in the binary,
// when it recorded a real one rather than "(devel)".
func resolveVersion(stamped string, read func() (*debug.BuildInfo, bool)) string {
	if stamped != "dev" {
		return stamped
	}
	if info, ok := read(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return stamped
}

const usage = `usage: doppler [--config PATH] <command>

commands:
  version    print the version and exit
  validate   check the configuration and print it with secrets redacted
  run        sync once and exit (1 if the sync failed)
  serve      sync on a schedule and serve /healthz and /status

flags (before or after the command):
  --config PATH   configuration file

config: --config, else $DOPPLER_CONFIG, else /etc/doppler/doppler.yaml if present; DOPPLER_* env vars override
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	code := runContext(ctx, os.Args[1:], os.Environ(), os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run is the entry point without a context or environment of its own; see runContext.
func run(args []string, stdout, stderr io.Writer) int {
	return runContext(context.Background(), args, os.Environ(), stdout, stderr)
}

// runContext is the testable entry point: it dispatches args to a subcommand and returns the
// process exit code (0 success, 1 failed sync, 2 usage or configuration error). Cancelling ctx
// stops serve.
func runContext(ctx context.Context, args []string, env []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doppler", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { _, _ = io.WriteString(stderr, usage) }
	configFlag := fs.String("config", "", "configuration file")
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if fs.NArg() == 0 {
		_, _ = io.WriteString(stderr, usage)
		return exitUsage
	}
	cmd := fs.Arg(0)
	// Flags may follow the command too (`doppler run --config FILE`); the flag package stops at
	// the first non-flag, so the rest is parsed again. Anything left over is a mistake.
	if code, ok := parseFlags(fs, fs.Args()[1:]); !ok {
		return code
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "doppler: unexpected argument %q\n\n%s", fs.Arg(0), usage)
		return exitUsage
	}
	if cmd == "version" {
		_, _ = fmt.Fprintf(stdout, "doppler %s\n", resolveVersion(version, debug.ReadBuildInfo))
		return exitOK
	}
	getenv := func(key string) string { return lookupEnv(env, key) }
	path := config.ResolvePath(*configFlag, getenv, fileExists)
	switch cmd {
	case "validate":
		return runValidate(path, env, stdout, stderr)
	case "run":
		return runOnce(ctx, path, env, stderr)
	case "serve":
		return runServe(ctx, path, env, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "doppler: unknown command %q\n\n%s", cmd, usage)
		return exitUsage
	}
}

// parseFlags parses args into fs. When it returns false, the command ends with the exit code:
// 0 after --help, 2 for a bad flag (the flag package has already printed the error and usage).
func parseFlags(fs *flag.FlagSet, args []string) (int, bool) {
	err := fs.Parse(args)
	switch {
	case err == nil:
		return exitOK, true
	case errors.Is(err, flag.ErrHelp):
		return exitOK, false
	default:
		return exitUsage, false
	}
}

// lookupEnv returns the last value set for key in env, like os.Getenv over that environment.
func lookupEnv(env []string, key string) string {
	val := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			val = v
		}
	}
	return val
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
