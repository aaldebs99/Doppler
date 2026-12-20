//go:build e2e

// Package e2e runs Doppler against real Pi-hole containers that this harness starts on a private
// docker network, and checks its core promise: replicas converge, a run with nothing to change
// makes no writes, and FTL restarts only when CNAME records change. It drives the docker CLI
// through os/exec and never touches any Pi-hole it did not start itself.
package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The Pi-hole images under test, pinned by version and digest. Both come from Docker Hub, where
// Renovate gets the release dates its 3-day soak needs. Every scenario runs against each of them.
//
// officialImage is what most people run. jacklulImage is the official image with
// pihole-updatelists added on top (the same FTL and API), and what the maintainer runs in
// production.
const (
	// renovate: datasource=docker depName=pihole/pihole
	officialImage = "pihole/pihole:2026.11.0@sha256:66c798d79a95c2691f280329c3611dba1746117c61c9f331907ca35a06a52778"
	// renovate: datasource=docker depName=jacklul/pihole
	jacklulImage = "jacklul/pihole:2026.11.0@sha256:477bcfdc5d6f32d8dc67ba0a0d71e154197dbabbc1be632f0aaf085102276223"
)

// piholeImages names each image for its subtest.
var piholeImages = []struct{ name, ref string }{
	{"official", officialImage},
	{"jacklul", jacklulImage},
}

// dopplerImage is the Doppler image TestMain builds from the repository's Dockerfile: the
// artifact users deploy, run by the container scenario.
const dopplerImage = "doppler:e2e"

const (
	// startTimeout bounds a fresh container's first boot (database creation, gravity import).
	startTimeout = 3 * time.Minute
	// readyTimeout bounds each readiness wait after a run, which may have restarted FTL.
	readyTimeout = 60 * time.Second
	// logTail is how much of each FTL.log a failed test prints.
	logTail = "80"
	// ftlLog is FTL's log inside the container; restart detection counts its start banners.
	ftlLog = "/var/log/pihole/FTL.log"
	// startBanner opens every FTL start, the first one and every in-place restart alike.
	startBanner = "########## FTL started"
	// restartRequest is logged once per restart FTL is asked for (a restart=true config write,
	// restartdns), even when several requests in quick succession end in a single restart.
	restartRequest = "INFO: Restarting FTL:"
)

var (
	// skipReason is set by TestMain when docker is unavailable; every test skips with it.
	skipReason string
	// dopplerBin is the doppler binary TestMain builds for the one-shot scenario.
	dopplerBin string
)

// TestMain skips the package without docker, builds ./cmd/doppler into test/e2e/tmp and the Doppler
// image as doppler:e2e. In CI (CI set) a missing docker is a failure: a silent skip there would pass
// a job that tested nothing.
func TestMain(m *testing.M) {
	ctx := context.Background()
	if out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.ServerVersion}}").CombinedOutput(); err != nil {
		msg := fmt.Sprintf("e2e: docker is not available (%v: %s)", err, bytes.TrimSpace(out))
		if os.Getenv("CI") != "" {
			_, _ = fmt.Fprintln(os.Stderr, msg+"; failing because CI is set")
			os.Exit(1)
		}
		skipReason = msg + "; skipping the end-to-end tests"
		os.Exit(m.Run())
	}
	bin, err := buildDoppler(ctx)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "e2e:", err)
		os.Exit(1)
	}
	dopplerBin = bin
	if err := buildImage(ctx); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "e2e:", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// buildImage builds the repository's Dockerfile as dopplerImage. BuildKit's cache keeps repeat
// builds fast; the tag is overwritten on every run.
func buildImage(ctx context.Context) error {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		return err
	}
	if _, err := docker(ctx, nil, "build", "--quiet", "--build-arg", "VERSION=e2e", "--tag", dopplerImage, root); err != nil {
		return fmt.Errorf("build the doppler image: %w", err)
	}
	return nil
}

// buildDoppler compiles cmd/doppler into tmp/doppler next to this package (gitignored).
func buildDoppler(ctx context.Context) (string, error) {
	dir, err := filepath.Abs("tmp")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	bin := filepath.Join(dir, "doppler")
	cmd := exec.CommandContext(ctx, "go", "build", "-o", bin, "github.com/aaldebs99/doppler/cmd/doppler")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build doppler: %w\n%s", err, out)
	}
	return bin, nil
}

func requireDocker(t *testing.T) {
	t.Helper()
	if skipReason != "" {
		t.Skip(skipReason)
	}
}

// randomHex returns n random bytes as hex.
func randomHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// docker runs the docker CLI. env is added to the inherited environment, so a value passed as a
// bare `-e NAME` never appears on a command line or in an error message.
func docker(ctx context.Context, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// keep reports whether DOPPLER_E2E_KEEP=1 asks to leave the containers and network behind.
func keep() bool { return os.Getenv("DOPPLER_E2E_KEEP") == "1" }

// cleanupCtx is for t.Cleanup work, which runs after t.Context() is cancelled.
func cleanupCtx(t *testing.T) context.Context { return context.WithoutCancel(t.Context()) }

// newNetwork creates the private network doppler-e2e-<id> for one test, removed at cleanup.
func newNetwork(t *testing.T, id string) string {
	t.Helper()
	name := "doppler-e2e-" + id
	if _, err := docker(t.Context(), nil, "network", "create", name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if keep() {
			t.Logf("DOPPLER_E2E_KEEP=1: leaving network %s", name)
			return
		}
		if _, err := docker(cleanupCtx(t), nil, "network", "rm", name); err != nil {
			t.Errorf("remove network: %v", err)
		}
	})
	return name
}

// container is one Pi-hole this harness started. URL is http://127.0.0.1:<published port>.
type container struct{ Name, URL, Password string }

// startPihole starts image on network with a random API password and its web port published on a
// random loopback port, and waits until it answers logins and DNS. At cleanup it is removed, after
// its FTL.log tail is printed if the test failed.
func startPihole(t *testing.T, image, network, name string, extraEnv ...string) container {
	t.Helper()
	c := container{Name: name, Password: randomHex(t, 16)}
	args := []string{
		"run", "-d", "--name", name, "--network", network, "--hostname", name,
		"-e", "FTLCONF_webserver_api_password", "-e", "FTLCONF_dns_upstreams=1.1.1.1",
		"-p", "127.0.0.1::80",
	}
	for _, e := range extraEnv {
		args = append(args, "-e", e)
	}
	args = append(args, image)
	// Registered first: a run that fails after creating the container must not leave it behind.
	t.Cleanup(func() { removeContainer(t, c) })
	if _, err := docker(t.Context(), []string{"FTLCONF_webserver_api_password=" + c.Password}, args...); err != nil {
		t.Fatal(err)
	}
	out, err := docker(t.Context(), nil, "port", name, "80/tcp")
	if err != nil {
		t.Fatal(err)
	}
	c.URL = "http://" + strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	waitReady(t, c, startTimeout)
	return c
}

// waitReady waits until the container answers logins (POST /api/auth) and DNS, each within
// timeout. After a run it must be called for every container before anything is asserted or
// seeded: a restart=true CNAME write restarts FTL right after answering it.
func waitReady(t *testing.T, c container, timeout time.Duration) {
	t.Helper()
	waitAPI(t, c, timeout)
	waitDNS(t, c, timeout)
}

func removeContainer(t *testing.T, c container) {
	ctx := cleanupCtx(t)
	if t.Failed() {
		out, err := docker(ctx, nil, "exec", c.Name, "tail", "-n", logTail, ftlLog)
		t.Logf("last %s lines of %s on %s (err %v):\n%s", logTail, ftlLog, c.Name, err, out)
	}
	if keep() {
		t.Logf("DOPPLER_E2E_KEEP=1: leaving container %s at %s", c.Name, c.URL)
		return
	}
	if _, err := docker(ctx, nil, "rm", "-f", "-v", c.Name); err != nil {
		t.Errorf("remove container: %v", err)
	}
}

// restartMarkers counts FTL start banners in the container's FTL.log: 1 after the first start,
// plus one per in-place restart.
func restartMarkers(t *testing.T, c container) int {
	t.Helper()
	return countLog(t, c, startBanner)
}

// restartRequests counts the restarts FTL was asked for, by its log.
func restartRequests(t *testing.T, c container) int {
	t.Helper()
	return countLog(t, c, restartRequest)
}

// countLog counts the lines of the container's FTL.log that contain text.
func countLog(t *testing.T, c container, text string) int {
	t.Helper()
	out, err := docker(t.Context(), nil, "exec", c.Name, "grep", "-c", "-F", text, ftlLog)
	// grep -c prints 0 and exits 1 when nothing matches.
	if err != nil && strings.TrimSpace(out) != "0" {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		t.Fatalf("count %q in %s on %s: %v", text, ftlLog, c.Name, err)
	}
	return n
}

// dig asks the container's own resolver, and returns the trimmed short answer ("" for none).
func dig(t *testing.T, c container, name, qtype string) string {
	t.Helper()
	out, err := docker(t.Context(), nil, "exec", c.Name, "dig", "+short", "+time=2", "+tries=1", "@127.0.0.1", name, qtype)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// eventually polls cond every 250ms until it holds or timeout passes, then fails with what the
// last attempt reported.
func eventually(t *testing.T, timeout time.Duration, what string, cond func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		ok, last := cond()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: not true after %v (last: %s)", what, timeout, last)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// waitDNS waits until the container's resolver answers pi.hole.
func waitDNS(t *testing.T, c container, timeout time.Duration) {
	t.Helper()
	eventually(t, timeout, "DNS on "+c.Name, func() (bool, string) {
		out, err := docker(t.Context(), nil, "exec", c.Name, "dig", "+short", "+time=1", "+tries=1", "@127.0.0.1", "pi.hole")
		return err == nil && strings.TrimSpace(out) != "", fmt.Sprintf("%q %v", out, err)
	})
}

// apiCall sends one raw API request (path after /api) and decodes a JSON answer into out.
func apiCall(ctx context.Context, c container, method, sid, path string, body, out any) error {
	var rdr io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+"/api"+path, rdr)
	if err != nil {
		return err
	}
	if sid != "" {
		req.Header.Set("X-FTL-SID", sid)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s %s on %s: status %d: %s", method, path, c.Name, resp.StatusCode, data)
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

// rawLogin opens a session for raw requests. The caller must defer rawLogout.
func rawLogin(t *testing.T, c container) string {
	t.Helper()
	var resp struct {
		Session struct {
			SID string `json:"sid"`
		} `json:"session"`
	}
	if err := apiCall(t.Context(), c, http.MethodPost, "", "/auth", map[string]string{"password": c.Password}, &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Session.SID
}

func rawLogout(t *testing.T, c container, sid string) {
	t.Helper()
	if err := apiCall(cleanupCtx(t), c, http.MethodDelete, sid, "/auth", nil, nil); err != nil {
		t.Errorf("harness logout: %v", err)
	}
}

// rawPost seeds what the client has no method for, such as an adlist (POST /api/lists).
func rawPost(t *testing.T, c container, sid, path string, body any) {
	t.Helper()
	if err := apiCall(t.Context(), c, http.MethodPost, sid, path, body, nil); err != nil {
		t.Fatal(err)
	}
}
