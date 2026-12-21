package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/pihole"
)

const secretPassword = "hunter2-secret"

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "doppler.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func pairConfig(primary, replica *fakePihole, extra string) string {
	return fmt.Sprintf("primary:\n  url: %s\n  password: %s\nreplicas:\n  - url: %s\n%s",
		primary.URL, secretPassword, replica.URL, extra)
}

func exec(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runContext(context.Background(), args, []string{"HOME=/nonexistent"}, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestRun_ValidateRedacts(t *testing.T) {
	a, b := newFakePihole(t), newFakePihole(t)
	path := writeConfig(t, pairConfig(a, b, ""))

	code, stdout, stderr := exec(t, "--config", path, "validate")

	if code != 0 {
		t.Fatalf("exit = %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "[redacted]") {
		t.Errorf("stdout lacks [redacted]:\n%s", stdout)
	}
	if strings.Contains(stdout+stderr, secretPassword) {
		t.Errorf("output leaks the password:\n%s%s", stdout, stderr)
	}
}

func TestRun_ValidateError(t *testing.T) {
	path := writeConfig(t, "primary:\n  url: http://x.example\n")

	code, stdout, stderr := exec(t, "--config", path, "validate")

	if code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(stderr, "replicas") {
		t.Errorf("stderr = %q, want it to name replicas", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
}

func TestRun_Help(t *testing.T) {
	code, _, stderr := exec(t, "--help")
	if code != 0 || !strings.Contains(stderr, "serve") {
		t.Errorf("exit = %d, stderr = %q", code, stderr)
	}
	if code, _, _ := exec(t, "--bogus", "run"); code != 2 {
		t.Errorf("unknown flag exit = %d, want 2", code)
	}
}

func TestRun_RunOneShotSuccess(t *testing.T) {
	a, b := newFakePihole(t), newFakePihole(t)
	path := writeConfig(t, pairConfig(a, b, ""))

	code, _, stderr := exec(t, "--config", path, "run")

	if code != 0 {
		t.Fatalf("exit = %d, stderr %q", code, stderr)
	}
}

// `doppler run --config FILE` is how people type it; the flag must not be dropped because it
// follows the subcommand.
func TestRun_ConfigFlagAfterCommand(t *testing.T) {
	a, b := newFakePihole(t), newFakePihole(t)
	path := writeConfig(t, pairConfig(a, b, ""))

	for _, args := range [][]string{
		{"run", "--config", path},
		{"run", "--config=" + path},
		{"validate", "--config", path},
	} {
		code, _, stderr := exec(t, args...)
		if code != 0 {
			t.Errorf("%q: exit = %d, stderr %q", args, code, stderr)
		}
	}
}

// Anything after the subcommand that is not a flag is a mistake, never silently ignored.
func TestRun_StrayArgumentsRejected(t *testing.T) {
	a, b := newFakePihole(t), newFakePihole(t)
	path := writeConfig(t, pairConfig(a, b, ""))

	for _, args := range [][]string{
		{"--config", path, "run", "extra"},
		{"run", "--config", path, "extra"},
		{"version", "extra"},
		{"run", "--bogus"},
	} {
		code, stdout, stderr := exec(t, args...)
		if code != 2 {
			t.Errorf("%q: exit = %d, want 2", args, code)
		}
		if !strings.Contains(stderr, "usage") {
			t.Errorf("%q: stderr = %q, want usage", args, stderr)
		}
		if stdout != "" {
			t.Errorf("%q: stdout = %q, want empty", args, stdout)
		}
	}
}

func TestRun_RunFailureExit1(t *testing.T) {
	a, b := newFakePihole(t), newFakePihole(t)
	b.failing.Store(true)
	var posts atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
		}
	}))
	t.Cleanup(hook.Close)
	extra := "http:\n  retries: 0\nwebhooks:\n  failure: " + hook.URL + "/fail\n"
	path := writeConfig(t, pairConfig(a, b, extra))

	code, _, stderr := exec(t, "--config", path, "run")

	if code != 1 {
		t.Fatalf("exit = %d, want 1, stderr %q", code, stderr)
	}
	if got := posts.Load(); got != 1 {
		t.Errorf("failure webhook posts = %d, want 1", got)
	}
}

func TestRun_ServeRequiresSchedule(t *testing.T) {
	a, b := newFakePihole(t), newFakePihole(t)
	path := writeConfig(t, pairConfig(a, b, ""))

	code, _, stderr := exec(t, "--config", path, "serve")

	if code != 2 || !strings.Contains(stderr, "schedule") {
		t.Errorf("exit = %d, stderr = %q", code, stderr)
	}
}

// syncBuffer is a bytes.Buffer safe for the serve goroutine to write while the test reads.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func boundAddr(t *testing.T, logs *syncBuffer) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sc := bufio.NewScanner(strings.NewReader(logs.String()))
		for sc.Scan() {
			var line struct {
				Msg  string `json:"msg"`
				Addr string `json:"addr"`
			}
			if json.Unmarshal(sc.Bytes(), &line) == nil && line.Addr != "" {
				return line.Addr
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no listening log line in %q", logs.String())
	return ""
}

func getStatus(url string) (int, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, http.NoBody)
	if err != nil {
		return 0, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

// The health slack covers one run's retried requests, and under gravity onChange every replica's
// gravity run too, since they take turns and a run ticks only when it ends.
func TestHealthSlack(t *testing.T) {
	requests := 10 * time.Second * 4 // the default timeout, for the first attempt and 3 retries
	for _, tt := range []struct {
		name     string
		gravity  config.GravityMode
		replicas int
		want     time.Duration
	}{
		{"never, one replica", config.GravityNever, 1, requests},
		{"never, three replicas", config.GravityNever, 3, requests},
		{"onChange, one replica", config.GravityOnChange, 1, requests + pihole.GravityTimeout},
		{"onChange, three replicas", config.GravityOnChange, 3, requests + 3*pihole.GravityTimeout},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.Sync.AdLists.Gravity = tt.gravity
			cfg.Replicas = make([]config.Instance, tt.replicas)
			if got := healthSlack(cfg); got != tt.want {
				t.Errorf("healthSlack = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRun_ServeHealthAndShutdown(t *testing.T) {
	a, b := newFakePihole(t), newFakePihole(t)
	extra := "schedule:\n  interval: 1h\nlog:\n  format: json\nhealth:\n  listen: 127.0.0.1:0\n"
	path := writeConfig(t, pairConfig(a, b, extra))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout bytes.Buffer
	var logs syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- runContext(ctx, []string{"--config", path, "serve"}, nil, &stdout, &logs)
	}()

	addr := boundAddr(t, &logs)
	deadline := time.Now().Add(5 * time.Second)
	for {
		code, err := getStatus("http://" + addr + "/healthz")
		if err == nil && code == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("healthz never 200 (last %d, %v)", code, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()

	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit = %d, want 0; logs %s", code, logs.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop after cancel")
	}
}

func TestRun_JSONLogFormat(t *testing.T) {
	a, b := newFakePihole(t), newFakePihole(t)
	path := writeConfig(t, pairConfig(a, b, "log:\n  format: json\n  level: debug\n"))

	code, _, stderr := exec(t, "--config", path, "run")

	if code != 0 {
		t.Fatalf("exit = %d, stderr %q", code, stderr)
	}
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	if len(lines) == 0 || lines[0] == "" {
		t.Fatal("no log output")
	}
	for _, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Errorf("log line is not JSON: %q", l)
		}
	}
}

func TestRun_ServeFinishesInFlightRunOnShutdown(t *testing.T) {
	primary, replica := newFakePihole(t), newFakePihole(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once, releaseOnce sync.Once
	releaseRun := func() { releaseOnce.Do(func() { close(release) }) }
	// Runs before the fake's own Close (cleanups are LIFO), so a failing test never leaves a
	// handler blocked for Close to wait on.
	t.Cleanup(releaseRun)
	replica.onDomains = func() {
		once.Do(func() { close(entered) })
		<-release
	}
	var posts atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
		}
	}))
	t.Cleanup(hook.Close)
	extra := "schedule:\n  interval: 1h\nlog:\n  format: json\nhealth:\n  listen: 127.0.0.1:0\n" +
		"webhooks:\n  success: " + hook.URL + "/ok\n"
	body := fmt.Sprintf("primary:\n  url: %s\nreplicas:\n  - url: %s\n    password: %s\n%s",
		primary.URL, replica.URL, secretPassword, extra)
	path := writeConfig(t, body)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout bytes.Buffer
	var logs syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- runContext(ctx, []string{"--config", path, "serve"}, nil, &stdout, &logs)
	}()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("replica never read domains")
	}
	cancel()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logs.String(), "finishing current sync") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case code := <-done:
		t.Fatalf("serve returned %d before the in-flight run finished", code)
	default:
	}
	releaseRun()

	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit = %d, want 0; logs %s", code, logs.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop after the run finished")
	}
	if got := replica.logouts.Load(); got != 1 {
		t.Errorf("replica logouts = %d, want 1", got)
	}
	if got := posts.Load(); got != 1 {
		t.Errorf("success webhook posts = %d, want 1; logs %s", got, logs.String())
	}
}

// A signal during `doppler run` lets the current sync finish, like serve: cancelling it mid-way
// would leave a replica half-synced, and a restartdns fallback would run on a dead context.
func TestRun_RunFinishesCurrentSyncOnShutdown(t *testing.T) {
	primary, replica := newFakePihole(t), newFakePihole(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once, releaseOnce sync.Once
	releaseRun := func() { releaseOnce.Do(func() { close(release) }) }
	// Runs before the fake's own Close (cleanups are LIFO), so a failing test never leaves a
	// handler blocked for Close to wait on.
	t.Cleanup(releaseRun)
	replica.onDomains = func() {
		once.Do(func() { close(entered) })
		<-release
	}
	var posts atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
		}
	}))
	t.Cleanup(hook.Close)
	body := fmt.Sprintf("primary:\n  url: %s\nreplicas:\n  - url: %s\n    password: %s\nlog:\n  format: json\n"+
		"webhooks:\n  success: %s/ok\n", primary.URL, replica.URL, secretPassword, hook.URL)
	path := writeConfig(t, body)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout bytes.Buffer
	var logs syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- runContext(ctx, []string{"--config", path, "run"}, nil, &stdout, &logs)
	}()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("replica never read domains")
	}
	cancel()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logs.String(), "finishing current sync") && time.Now().Before(deadline) {
		select {
		case code := <-done:
			t.Fatalf("run returned %d before the in-flight sync finished; logs %s", code, logs.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
	select {
	case code := <-done:
		t.Fatalf("run returned %d before the in-flight sync finished", code)
	default:
	}
	releaseRun()

	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit = %d, want 0; logs %s", code, logs.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not return after the sync finished")
	}
	if got := replica.logouts.Load(); got != 1 {
		t.Errorf("replica logouts = %d, want 1", got)
	}
	if got := posts.Load(); got != 1 {
		t.Errorf("success webhook posts = %d, want 1; logs %s", got, logs.String())
	}
}
