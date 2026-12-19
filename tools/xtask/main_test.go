package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/aaldebs99/doppler/tools/xtask/internal/report"
)

func TestRun_UsageErrorsExit2BeforeTouchingTheRepo(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "no command", args: nil},
		{name: "unknown command", args: []string{"bogus"}},
		{name: "ratchet without a name", args: []string{"ratchet"}},
		{name: "unknown ratchet", args: []string{"ratchet", "bogus"}},
		{name: "extra argument", args: []string{"ratchet", "lines", "extra"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := run(t.Context(), tc.args, &stdout, &stderr)

			if code != 2 {
				t.Errorf("exit code = %d, want 2", code)
			}
			if !strings.Contains(stderr.String(), "usage: xtask") {
				t.Errorf("stderr = %q, want the usage text", stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want empty", stdout.String())
			}
		})
	}
}

func TestRun_HelpGoesToStdout(t *testing.T) {
	var stdout, stderr bytes.Buffer

	code := run(t.Context(), []string{"help"}, &stdout, &stderr)

	if code != 0 || !strings.Contains(stdout.String(), "ratchet complexity") || stderr.Len() != 0 {
		t.Errorf("run(help) = %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}

func TestEmit_MapsOutcomesToStreamsAndExitCodes(t *testing.T) {
	passing := report.New("demo", "3 files")
	failing := report.New("demo", "3 files")
	failing.Push("thing(s) broke", []string{"a"}, "fix it")

	for _, tc := range []struct {
		name       string
		rep        *report.Report
		err        error
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "pass", rep: passing, wantCode: 0, wantStdout: "xtask demo: ok — 3 files\n"},
		{
			name: "violation", rep: failing,
			wantCode: 1, wantStderr: "xtask demo: FAILED — 1 problem(s)\n",
		},
		{
			name: "cannot run", err: errors.New("boom"),
			wantCode: 2, wantStderr: "xtask: error: boom\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := emit(tc.rep, tc.err, &stdout, &stderr)

			if code != tc.wantCode {
				t.Errorf("exit code = %d, want %d", code, tc.wantCode)
			}
			if stdout.String() != tc.wantStdout {
				t.Errorf("stdout = %q, want %q", stdout.String(), tc.wantStdout)
			}
			stderrOK := strings.HasSuffix(stderr.String(), tc.wantStderr)
			if tc.wantStderr == "" {
				stderrOK = stderr.Len() == 0
			}
			if !stderrOK {
				t.Errorf("stderr = %q, want it to end with %q", stderr.String(), tc.wantStderr)
			}
		})
	}
}
