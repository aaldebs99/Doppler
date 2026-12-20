//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aaldebs99/doppler/internal/pihole"
)

const (
	// serveInterval is the container's schedule: short, so a test sees several ticks quickly.
	serveInterval = 2 * time.Second
	// serveTimeout bounds each wait on the serve container (first sync, a later no-op tick).
	serveTimeout = 90 * time.Second
)

// containerServe runs the Doppler image the way it is deployed: read-only root filesystem, every
// capability dropped, no privilege escalation, the image's own non-root user and default command,
// and its configuration plus password files mounted at /etc/doppler, the default config path. It
// checks validate, a dry run, then serve: it converges the replicas on its schedule without
// restarting FTL, answers /healthz and /status, keeps later ticks to no writes, never prints a
// password, and exits 0 when stopped.
func containerServe(t *testing.T, e *env) {
	withSession(t, e.p, func(cl *pihole.Client) {
		addDomains(t, cl, pihole.DomainInput{
			Domain: "container.example", Type: pihole.ListDeny, Kind: pihole.MatchExact, Comment: "added for the container", Enabled: true,
		})
		addConfig(t, cl, pihole.PathDNSHosts, "10.0.0.7 tv.lan")
	})
	dir := containerConfig(t, e)
	secrets := []string{e.p.Password, e.r.Password, e.ro.Password}

	out := runDoppler(t, e, dir, nil, "validate")
	if !strings.Contains(out, "[redacted]") {
		t.Errorf("validate output has no [redacted] password:\n%s", out)
	}
	noSecrets(t, "validate output", out, secrets)

	beforeR := snapshotOf(t, e.r)
	out = runDoppler(t, e, dir, []string{"DOPPLER_DRY_RUN=true"}, "run")
	if !strings.Contains(out, "planned=true") {
		t.Errorf("dry run planned nothing:\n%s", out)
	}
	noSecrets(t, "dry-run output", out, secrets)
	equal(t, "R after the dry run", snapshotOf(t, e.r), beforeR)

	before, started := e.marks(t), time.Now()
	srv := startServe(t, e, dir)
	e.waitConverged(t)
	converged := time.Now()
	if code := srv.get(t, "/healthz"); code != http.StatusOK {
		t.Errorf("/healthz = %d, want 200", code)
	}
	eventually(t, serveTimeout, "a no-op tick after convergence", func() (bool, string) {
		st := srv.status(t)
		return st.idleSince(converged), fmt.Sprintf("%+v", st)
	})
	logs := srv.stop(t)
	if !strings.Contains(logs, `msg="serving health"`) {
		t.Errorf("serve logs lack the health listener line:\n%s", logs)
	}
	noSecrets(t, "serve logs", logs, secrets)
	run := outcome{logs: logs, started: started, before: before}
	e.noRestarts(t, run, e.all()...)
	e.settle(t, run)
}

// containerConfig writes doppler.yaml and one password file per instance (each ending in a
// newline, as Kubernetes Secrets often do) into a directory the container mounts at /etc/doppler.
// The container reaches the Pi-holes by name on the shared network. Directory and files are
// world-readable because the image runs as its own user (65532), as a Kubernetes Secret volume
// with the default mode 0644 would be.
func containerConfig(t *testing.T, e *env) string {
	t.Helper()
	dir := t.TempDir()
	must(t, os.Chmod(dir, 0o755))
	write := func(name, content string) {
		path := filepath.Join(dir, name)
		must(t, os.WriteFile(path, []byte(content), 0o600))
		must(t, os.Chmod(path, 0o644))
	}
	write("primary.password", e.p.Password+"\n")
	write("replica.password", e.r.Password+"\n")
	write("pinned.password", e.ro.Password+"\n")
	write("doppler.yaml", fmt.Sprintf(`primary:
  url: "http://%s"
  passwordFile: /etc/doppler/primary.password
replicas:
  - url: "http://%s"
    passwordFile: /etc/doppler/replica.password
  - url: "http://%s"
    passwordFile: /etc/doppler/pinned.password
schedule:
  interval: %s
log:
  level: debug
`, e.p.Name, e.r.Name, e.ro.Name, serveInterval))
	return dir
}

// hardened are the docker run flags every Doppler container gets.
func hardened(e *env, dir string) []string {
	return []string{
		"--network", e.network, "--read-only", "--cap-drop", "ALL",
		"--security-opt", "no-new-privileges", "-v", dir + ":/etc/doppler:ro",
	}
}

// runDoppler runs one Doppler command in a throwaway container and returns its combined output.
// A non-zero exit fails the test.
func runDoppler(t *testing.T, e *env, dir string, env []string, args ...string) string {
	t.Helper()
	cmdArgs := append([]string{"run", "--rm"}, hardened(e, dir)...)
	for _, kv := range env {
		cmdArgs = append(cmdArgs, "-e", kv)
	}
	cmdArgs = append(cmdArgs, dopplerImage)
	cmdArgs = append(cmdArgs, args...)
	output, err := exec.CommandContext(t.Context(), "docker", cmdArgs...).CombinedOutput()
	t.Logf("doppler %s in the container:\n%s", strings.Join(args, " "), output)
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		t.Fatalf("doppler %s exited %d, want 0", strings.Join(args, " "), exit.ExitCode())
	case err != nil:
		t.Fatalf("doppler %s: %v", strings.Join(args, " "), err)
	}
	return string(output)
}

// serveContainer is a running `doppler serve` container and its published health port.
type serveContainer struct{ name, base string }

// startServe starts the image with its default command (serve) and the health port published on a
// random loopback port. At cleanup it is removed, after its logs are printed if the test failed.
func startServe(t *testing.T, e *env, dir string) serveContainer {
	t.Helper()
	s := serveContainer{name: strings.TrimSuffix(e.p.Name, "-primary") + "-doppler"}
	t.Cleanup(func() {
		ctx := cleanupCtx(t)
		if t.Failed() {
			out, err := containerLogs(ctx, s.name)
			t.Logf("logs of %s (err %v):\n%s", s.name, err, out)
		}
		if keep() {
			t.Logf("DOPPLER_E2E_KEEP=1: leaving container %s", s.name)
			return
		}
		if _, err := docker(ctx, nil, "rm", "-f", s.name); err != nil {
			t.Errorf("remove container: %v", err)
		}
	})
	args := append([]string{"run", "-d", "--name", s.name, "-p", "127.0.0.1::8080"}, hardened(e, dir)...)
	if _, err := docker(t.Context(), nil, append(args, dopplerImage)...); err != nil {
		t.Fatal(err)
	}
	out, err := docker(t.Context(), nil, "port", s.name, "8080/tcp")
	if err != nil {
		t.Fatal(err)
	}
	s.base = "http://" + strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	eventually(t, serveTimeout, "/healthz on "+s.name, func() (bool, string) {
		code := s.get(t, "/healthz")
		return code == http.StatusOK, fmt.Sprintf("status %d", code)
	})
	return s
}

var healthClient = &http.Client{Timeout: 5 * time.Second}

// get requests path from the health server and returns the status code (0 if unreachable).
func (s serveContainer) get(t *testing.T, path string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.base+path, nil)
	must(t, err)
	resp, err := healthClient.Do(req)
	if err != nil {
		return 0
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// serveStatus is the part of /status the scenario reads.
type serveStatus struct {
	LastTick *time.Time `json:"lastTick"`
	Report   *struct {
		Failed   bool `json:"failed"`
		Replicas []struct {
			URL    string                     `json:"url"`
			Counts map[string]json.RawMessage `json:"counts"`
			Errors []string                   `json:"errors"`
		} `json:"replicas"`
	} `json:"report"`
}

// status fetches and decodes /status; an unreachable or undecodable answer is a zero status.
func (s serveContainer) status(t *testing.T) serveStatus {
	t.Helper()
	var st serveStatus
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.base+"/status", nil)
	must(t, err)
	resp, err := healthClient.Do(req)
	if err != nil {
		return st
	}
	defer func() { _ = resp.Body.Close() }()
	_ = json.NewDecoder(resp.Body).Decode(&st)
	return st
}

// idleSince reports whether a run that started after t succeeded with no writes anywhere.
func (st serveStatus) idleSince(t time.Time) bool {
	if st.LastTick == nil || st.Report == nil || !st.LastTick.After(t) || st.Report.Failed {
		return false
	}
	for _, r := range st.Report.Replicas {
		if len(r.Counts) > 0 || len(r.Errors) > 0 {
			return false
		}
	}
	return len(st.Report.Replicas) > 0
}

// stop sends SIGTERM through docker stop, requires exit code 0, and returns the container's logs.
func (s serveContainer) stop(t *testing.T) string {
	t.Helper()
	if _, err := docker(t.Context(), nil, "stop", "--time", "30", s.name); err != nil {
		t.Fatal(err)
	}
	code, err := docker(t.Context(), nil, "inspect", "--format", "{{.State.ExitCode}}", s.name)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(code) != "0" {
		t.Errorf("serve exited %s after docker stop, want 0", strings.TrimSpace(code))
	}
	logs, err := containerLogs(t.Context(), s.name)
	if err != nil {
		t.Fatal(err)
	}
	return logs
}

// containerLogs returns a container's stdout and stderr together. Doppler logs to stderr, which
// `docker logs` replays on its own stderr, so the docker helper (stdout only) would see nothing.
func containerLogs(ctx context.Context, name string) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", "logs", name).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("docker logs %s: %w", name, err)
	}
	return string(out), nil
}

// waitConverged waits until R matches P (apart from its protected replica-only group legacy) and
// RO matches P apart from its pinned dns.hosts.
func (e *env) waitConverged(t *testing.T) {
	t.Helper()
	eventually(t, serveTimeout, "the serve container converges R and RO", func() (bool, string) {
		want := snapshotOf(t, e.p)
		r, ro := snapshotOf(t, e.r), snapshotOf(t, e.ro)
		delete(r.Groups, "legacy")
		ro.Hosts = want.Hosts
		return equalState(r, want) && equalState(ro, want), fmt.Sprintf("R %+v RO %+v want %+v", r, ro, want)
	})
}

// noSecrets fails the test if text contains any of the passwords, without printing them.
func noSecrets(t *testing.T, what, text string, secrets []string) {
	t.Helper()
	for i, s := range secrets {
		if strings.Contains(text, s) {
			t.Errorf("%s contains Pi-hole password #%d", what, i+1)
		}
	}
}

// equalState compares two normalized Pi-hole states.
func equalState(got, want normalized) bool { return reflect.DeepEqual(got, want) }
