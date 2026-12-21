package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"
)

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDefault(t *testing.T) {
	d := Default()
	if !d.Sync.Domains || !d.Sync.Groups || !d.Sync.DNSHosts || !d.Sync.CNAMEs.Enabled {
		t.Errorf("sync defaults: %+v", d.Sync)
	}
	if d.Sync.CNAMEs.OnChange != OnChangeRestart {
		t.Errorf("onChange = %q", d.Sync.CNAMEs.OnChange)
	}
	if d.Sync.AdLists != (AdListSync{Enabled: true, Gravity: GravityNever}) || !d.Sync.Clients {
		t.Errorf("adlist/client defaults: %+v", d.Sync)
	}
	if !d.Prune.Enabled || d.Prune.AllowEmptyPrimary {
		t.Errorf("prune defaults: %+v", d.Prune)
	}
	if d.HTTP.Timeout != Duration(10*time.Second) || d.HTTP.Retries != 3 || d.HTTP.TLSSkipVerify {
		t.Errorf("http defaults: %+v", d.HTTP)
	}
	if d.Log.Level != LogLevelInfo || d.Log.Format != LogFormatText {
		t.Errorf("log defaults: %+v", d.Log)
	}
	if d.Health.Listen != ":8080" || d.DryRun {
		t.Errorf("health/dryRun defaults: %+v", d)
	}
}

const fullYAML = `
primary: { url: http://pihole-0.pihole.pihole.svc, passwordFile: /run/secrets/primary }
replicas:
  - { url: http://pihole-1.pihole.pihole.svc, password: hunter2 }
schedule: { interval: 10m }
sync: { domains: true, groups: false, dnsHosts: true, cnames: { enabled: true, onChange: defer } }
prune: { enabled: false, allowEmptyPrimary: true }
dryRun: true
http: { timeout: 5s, retries: 1, tlsSkipVerify: true }
log: { level: debug, format: json }
webhooks: { success: "https://hc.example/ok", failureFile: /run/secrets/fail }
health: { listen: ":9090" }
`

func TestLoad_YAMLFull(t *testing.T) {
	// Parse without Load so the *File paths (which Load would read) stay as written.
	cfg := Default()
	dec := yaml.NewDecoder(strings.NewReader(fullYAML))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Primary.URL != "http://pihole-0.pihole.pihole.svc" || cfg.Primary.PasswordFile != "/run/secrets/primary" {
		t.Errorf("primary: %+v", cfg.Primary)
	}
	if len(cfg.Replicas) != 1 || cfg.Replicas[0].Password.Reveal() != "hunter2" {
		t.Errorf("replicas: %+v", cfg.Replicas)
	}
	if cfg.Schedule.Interval != Duration(10*time.Minute) {
		t.Errorf("interval: %v", cfg.Schedule.Interval)
	}
	if cfg.Sync.Groups || cfg.Sync.CNAMEs.OnChange != OnChangeDefer || !cfg.Sync.Domains {
		t.Errorf("sync: %+v", cfg.Sync)
	}
	if cfg.Prune.Enabled || !cfg.Prune.AllowEmptyPrimary || !cfg.DryRun {
		t.Errorf("prune/dryRun: %+v", cfg)
	}
	if cfg.HTTP.Timeout != Duration(5*time.Second) || cfg.HTTP.Retries != 1 || !cfg.HTTP.TLSSkipVerify {
		t.Errorf("http: %+v", cfg.HTTP)
	}
	if cfg.Log.Level != LogLevelDebug || cfg.Log.Format != LogFormatJSON {
		t.Errorf("log: %+v", cfg.Log)
	}
	if cfg.Webhooks.Success.Reveal() != "https://hc.example/ok" || cfg.Webhooks.FailureFile != "/run/secrets/fail" {
		t.Errorf("webhooks: %+v", cfg.Webhooks)
	}
	if cfg.Health.Listen != ":9090" {
		t.Errorf("health: %+v", cfg.Health)
	}
}

func TestLoad_YAMLViaLoad(t *testing.T) {
	pw := writeFile(t, "pw", "s3cret\n")
	path := writeFile(t, "c.yaml", fmt.Sprintf(`
primary: { url: http://a.lan, passwordFile: %s }
replicas: [ { url: http://b.lan } ]
sync: { groups: false }
`, pw))
	cfg, err := Load(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Primary.Password.Reveal() != "s3cret" || cfg.Sync.Groups || !cfg.Sync.Domains {
		t.Errorf("unexpected: %+v", cfg)
	}
}

func TestLoad_EmptyFile(t *testing.T) {
	path := writeFile(t, "c.yaml", "")
	_, err := Load(path, []string{"DOPPLER_PRIMARY_URL=http://a.lan", "DOPPLER_REPLICAS_0_URL=http://b.lan"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLoad_UnknownYAMLKey(t *testing.T) {
	path := writeFile(t, "c.yaml", "primary:\n  url: http://a.lan\n  bogusKey: 1\n")
	_, err := Load(path, nil)
	if err == nil || !strings.Contains(err.Error(), "bogusKey") || !strings.Contains(err.Error(), "3") {
		t.Fatalf("want error naming bogusKey and line 3, got %v", err)
	}
}

func TestLoad_BadDuration(t *testing.T) {
	path := writeFile(t, "c.yaml", "http: { timeout: soon }\n")
	if _, err := Load(path, nil); err == nil || !strings.Contains(err.Error(), "soon") {
		t.Fatalf("got %v", err)
	}
}

func envOnly() []string {
	return []string{"DOPPLER_PRIMARY_URL=http://a.lan", "DOPPLER_REPLICAS_0_URL=http://b.lan"}
}

func TestLoad_EnvOverridesYAML(t *testing.T) {
	path := writeFile(t, "c.yaml", `
primary: { url: http://a.lan }
replicas: [ { url: http://b.lan } ]
sync: { cnames: { onChange: restart } }
http: { retries: 3, timeout: 10s }
prune: { enabled: true }
`)
	cfg, err := Load(path, []string{
		"DOPPLER_SYNC_CNAMES_ON_CHANGE=defer", "DOPPLER_HTTP_RETRIES=7", "DOPPLER_HTTP_TIMEOUT=2s",
		"DOPPLER_PRUNE_ENABLED=false", "DOPPLER_REPLICAS_0_URL=http://c.lan", "PATH=/bin",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sync.CNAMEs.OnChange != OnChangeDefer || cfg.HTTP.Retries != 7 ||
		cfg.HTTP.Timeout != Duration(2*time.Second) || cfg.Prune.Enabled || cfg.Replicas[0].URL != "http://c.lan" {
		t.Errorf("env did not win: %+v", cfg)
	}
}

func TestLoad_EnvOnly(t *testing.T) {
	cfg, err := Load("", append(envOnly(), "DOPPLER_REPLICAS_1_URL=http://c.lan", "DOPPLER_REPLICAS_1_PASSWORD=x"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Replicas) != 2 || cfg.Replicas[1].URL != "http://c.lan" || cfg.Replicas[1].Password.Reveal() != "x" {
		t.Errorf("replicas: %+v", cfg.Replicas)
	}
}

func TestLoad_EnvIndexGap(t *testing.T) {
	_, err := Load("", []string{"DOPPLER_PRIMARY_URL=http://a.lan", "DOPPLER_REPLICAS_2_URL=http://b.lan"})
	if err == nil || !strings.Contains(err.Error(), "DOPPLER_REPLICAS_2_URL") {
		t.Fatalf("got %v", err)
	}
}

func TestLoad_UnknownEnv(t *testing.T) {
	_, err := Load("", append(envOnly(), "DOPPLER_SYNC_DOMIANS=true"))
	if err == nil || !strings.Contains(err.Error(), "DOPPLER_SYNC_DOMIANS") {
		t.Fatalf("got %v", err)
	}
	_, err = Load("", append(envOnly(), "DOPPLER_REPLICAS_0_BOGUS=1"))
	if err == nil || !strings.Contains(err.Error(), "DOPPLER_REPLICAS_0_BOGUS") {
		t.Fatalf("got %v", err)
	}
}

func TestLoad_BadEnvValue(t *testing.T) {
	for _, kv := range []string{"DOPPLER_DRY_RUN=maybe", "DOPPLER_HTTP_RETRIES=many", "DOPPLER_HTTP_TIMEOUT=soon"} {
		if _, err := Load("", append(envOnly(), kv)); err == nil || !strings.Contains(err.Error(), strings.Split(kv, "=")[0]) {
			t.Errorf("%s: got %v", kv, err)
		}
	}
}

func TestLoad_IgnoresServiceLinkEnv(t *testing.T) {
	env := append(envOnly(),
		"DOPPLER_CONFIG=/etc/doppler/doppler.yaml",
		"DOPPLER_PORT=tcp://10.0.0.1:8080",
		"DOPPLER_PORT_8080_TCP=tcp://10.0.0.1:8080",
		"DOPPLER_PORT_8080_TCP_ADDR=10.0.0.1",
		"DOPPLER_PORT_8080_TCP_PORT=8080",
		"DOPPLER_PORT_8080_TCP_PROTO=tcp",
		"DOPPLER_SERVICE_HOST=10.0.0.1",
		"DOPPLER_SERVICE_PORT=8080",
		"DOPPLER_SERVICE_PORT_HTTP=8080",
		// Another Service whose name starts with doppler-: doppler-health.
		"DOPPLER_HEALTH_SERVICE_HOST=10.0.0.2",
		"DOPPLER_HEALTH_SERVICE_PORT=8080",
		"DOPPLER_HEALTH_PORT=tcp://10.0.0.2:8080",
		"DOPPLER_HEALTH_PORT_8080_TCP_ADDR=10.0.0.2",
		"DOPPLER_HEALTH_PORT_53_UDP_PROTO=udp",
		// doppler-replicas-0 must not add a replica.
		"DOPPLER_REPLICAS_0_SERVICE_HOST=10.0.0.3",
		"DOPPLER_REPLICAS_1_PORT=tcp://10.0.0.3:80",
		// A real key still applies next to the service links.
		"DOPPLER_HEALTH_LISTEN=:9090",
	)
	cfg, err := Load("", env)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Health.Listen != ":9090" || len(cfg.Replicas) != 1 {
		t.Errorf("health.listen = %q, replicas = %d; want :9090, 1", cfg.Health.Listen, len(cfg.Replicas))
	}
	// A typo is not a service link.
	for _, typo := range []string{"DOPPLER_HEALTH_LISTN=:9090", "DOPPLER_SERVICE_HOSTS=x", "DOPPLER_PORT_HTTP_TCP=x"} {
		if _, err := Load("", append(envOnly(), typo)); err == nil || !strings.Contains(err.Error(), "unknown environment variable") {
			t.Errorf("%s: got %v, want an unknown variable error", typo, err)
		}
	}
}

// The environment overrides the file for a secret and its *File twin as a pair: setting one of
// them in the environment drops the file's value for the other.
func TestLoad_EnvWinsForSecretPairs(t *testing.T) {
	envPW := writeFile(t, "env-pw", "from-env-file\n")
	yamlPW := writeFile(t, "yaml-pw", "from-yaml-file\n")
	envHook := writeFile(t, "env-hook", "https://hc.example/env-file\n")
	yamlHook := writeFile(t, "yaml-hook", "https://hc.example/yaml-file\n")
	for _, tt := range []struct {
		name, yaml string
		env        []string
		check      func(Config) bool
	}{
		{
			name: "env file over yaml inline",
			yaml: "primary: { url: http://a.lan, password: from-yaml }\nreplicas: [ { url: http://b.lan, password: from-yaml } ]\nwebhooks: { failure: https://hc.example/yaml }\n",
			env:  []string{"DOPPLER_PRIMARY_PASSWORD_FILE=" + envPW, "DOPPLER_REPLICAS_0_PASSWORD_FILE=" + envPW, "DOPPLER_WEBHOOKS_FAILURE_FILE=" + envHook},
			check: func(c Config) bool {
				return c.Primary.Password == "from-env-file" && c.Replicas[0].Password == "from-env-file" &&
					c.Webhooks.Failure == "https://hc.example/env-file"
			},
		},
		{
			name: "env inline over yaml file",
			yaml: fmt.Sprintf("primary: { url: http://a.lan, passwordFile: %q }\nreplicas: [ { url: http://b.lan, passwordFile: %q } ]\nwebhooks: { successFile: %q }\n", yamlPW, yamlPW, yamlHook),
			env:  []string{"DOPPLER_PRIMARY_PASSWORD=from-env", "DOPPLER_REPLICAS_0_PASSWORD=from-env", "DOPPLER_WEBHOOKS_SUCCESS=https://hc.example/env"},
			check: func(c Config) bool {
				return c.Primary.Password == "from-env" && c.Replicas[0].Password == "from-env" &&
					c.Webhooks.Success == "https://hc.example/env"
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Load(writeFile(t, "c.yaml", tt.yaml), tt.env)
			if err != nil {
				t.Fatal(err)
			}
			if !tt.check(cfg) {
				t.Errorf("env did not win: primary %q, replica %q, webhooks %q %q", cfg.Primary.Password.Reveal(),
					cfg.Replicas[0].Password.Reveal(), cfg.Webhooks.Success.Reveal(), cfg.Webhooks.Failure.Reveal())
			}
		})
	}
	// Both halves of a pair from the same source are still a conflict.
	both := fmt.Sprintf("primary: { url: http://a.lan, password: x, passwordFile: %q }\nreplicas: [ { url: http://b.lan } ]\n", yamlPW)
	if _, err := Load(writeFile(t, "c.yaml", both), nil); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Errorf("both in YAML: got %v, want mutually exclusive", err)
	}
	_, err := Load(writeFile(t, "c.yaml", "primary: { url: http://a.lan }\nreplicas: [ { url: http://b.lan } ]\n"),
		[]string{"DOPPLER_WEBHOOKS_FAILURE=https://hc.example/x", "DOPPLER_WEBHOOKS_FAILURE_FILE=" + envHook})
	if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Errorf("both in env: got %v, want mutually exclusive", err)
	}
}

func TestLoad_FileSecretsTrimTrailingNewline(t *testing.T) {
	for _, content := range []string{"s3cret\n", "s3cret\r\n", "s3cret"} {
		pw := writeFile(t, "pw", content)
		hook := writeFile(t, "hook", "https://hc.example/ok"+content[len("s3cret"):])
		cfg, err := Load("", append(envOnly(),
			"DOPPLER_PRIMARY_PASSWORD_FILE="+pw,
			"DOPPLER_REPLICAS_0_PASSWORD_FILE="+pw,
			"DOPPLER_WEBHOOKS_SUCCESS_FILE="+hook,
		))
		if err != nil {
			t.Fatalf("%q: %v", content, err)
		}
		if cfg.Primary.Password.Reveal() != "s3cret" || cfg.Replicas[0].Password.Reveal() != "s3cret" {
			t.Errorf("%q: passwords %q %q", content, cfg.Primary.Password.Reveal(), cfg.Replicas[0].Password.Reveal())
		}
		if cfg.Webhooks.Success.Reveal() != "https://hc.example/ok" {
			t.Errorf("%q: webhook %q", content, cfg.Webhooks.Success.Reveal())
		}
	}
}

func TestLoad_FileAndInlineConflict(t *testing.T) {
	pw := writeFile(t, "pw", "x")
	_, err := Load("", append(envOnly(), "DOPPLER_PRIMARY_PASSWORD=a", "DOPPLER_PRIMARY_PASSWORD_FILE="+pw))
	if err == nil || !strings.Contains(err.Error(), "primary.passwordFile") {
		t.Fatalf("got %v", err)
	}
}

// An explicitly set *File that holds nothing is a mistake (a missing secret key, an unfilled
// template), never an empty secret: an empty password means no authentication, and an empty
// failure URL turns failure alerts off.
func TestLoad_EmptySecretFile(t *testing.T) {
	for _, tt := range []struct{ env, want string }{
		{"DOPPLER_PRIMARY_PASSWORD_FILE", "primary.passwordFile: file is empty"},
		{"DOPPLER_REPLICAS_0_PASSWORD_FILE", "replicas[0].passwordFile: file is empty"},
		{"DOPPLER_WEBHOOKS_FAILURE_FILE", "webhooks.failureFile: file is empty"},
	} {
		for _, content := range []string{"", "\n", " \r\n\t\n"} {
			path := writeFile(t, "secret", content)
			_, err := Load("", append(envOnly(), tt.env+"="+path))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%s with %q: got %v, want %q", tt.env, content, err, tt.want)
			}
		}
	}
}

func TestLoad_UnreadableSecretFile(t *testing.T) {
	_, err := Load("", append(envOnly(), "DOPPLER_PRIMARY_PASSWORD_FILE=/nonexistent/doppler-pw"))
	if err == nil || !strings.Contains(err.Error(), "primary.passwordFile") {
		t.Fatalf("got %v", err)
	}
}

func TestLoad_ValidationRuns(t *testing.T) {
	if _, err := Load("", nil); err == nil || !strings.Contains(err.Error(), "primary.url") {
		t.Fatalf("got %v", err)
	}
}

func TestSecret_Redaction(t *testing.T) {
	s := Secret("hunter2")
	var empty Secret
	cfg := Config{Primary: Instance{Password: s}}

	renders := map[string]string{
		"%v":  fmt.Sprintf("%v", s),
		"%s":  s.String(),
		"%+v": fmt.Sprintf("%+v", cfg),
		"%#v": fmt.Sprintf("%#v", s),
	}
	jb, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	renders["json"] = string(jb)
	yb, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	renders["yaml"] = string(yb)
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "pw", s, "cfg", cfg.Primary)
	renders["slog"] = buf.String()

	for name, out := range renders {
		if strings.Contains(out, "hunter2") {
			t.Errorf("%s leaks: %s", name, out)
		}
		if !strings.Contains(out, "[redacted]") {
			t.Errorf("%s lacks [redacted]: %s", name, out)
		}
	}
	if s.Reveal() != "hunter2" {
		t.Error("Reveal must return the raw value")
	}
	if empty.String() != "" || fmt.Sprintf("%v", empty) != "" {
		t.Error("empty secret must stay empty")
	}
	if b, _ := json.Marshal(empty); string(b) != `""` {
		t.Errorf("empty json = %s", b)
	}
}

func TestDuration_MarshalYAML(t *testing.T) {
	out, err := yaml.Marshal(struct {
		D Duration `yaml:"d"`
	}{Duration(10 * time.Second)})
	if err != nil || strings.TrimSpace(string(out)) != "d: 10s" {
		t.Fatalf("%q %v", out, err)
	}
}

func TestResolvePath(t *testing.T) {
	none := func(string) string { return "" }
	env := func(k string) string {
		if k == "DOPPLER_CONFIG" {
			return "/env.yaml"
		}
		return ""
	}
	yes := func(string) bool { return true }
	no := func(string) bool { return false }
	tests := []struct {
		name   string
		flag   string
		getenv func(string) string
		exists func(string) bool
		want   string
	}{
		{"flag wins", "/flag.yaml", env, yes, "/flag.yaml"},
		{"env next", "", env, yes, "/env.yaml"},
		{"default if exists", "", none, yes, "/etc/doppler/doppler.yaml"},
		{"environment only", "", none, no, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ResolvePath(tt.flag, tt.getenv, tt.exists); got != tt.want {
				t.Errorf("got %q want %q", got, tt.want)
			}
		})
	}
}

const examplePath = "../../config/doppler.example.yaml"

func TestExampleConfigLoads(t *testing.T) {
	cfg := loadExample(t)
	if err := cfg.ValidateServe(); err != nil {
		t.Fatalf("ValidateServe: %v", err)
	}
	if cfg.Primary.Password.Reveal() != "primary-secret" || len(cfg.Replicas) == 0 {
		t.Errorf("example did not resolve its secrets: %+v", cfg)
	}
}

func loadExample(t *testing.T) Config {
	t.Helper()
	primary := writeFile(t, "primary", "primary-secret\n")
	replica := writeFile(t, "replica", "replica-secret\n")
	env := []string{
		"DOPPLER_PRIMARY_PASSWORD_FILE=" + primary,
		"DOPPLER_REPLICAS_0_PASSWORD_FILE=" + replica,
	}
	cfg, err := Load(examplePath, env)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg
}

// Every key the example sets, except the instances and the schedule (which have no default), is
// its default, so the example never advertises a value Doppler does not use.
func TestExampleDocumentsDefaults(t *testing.T) {
	cfg := loadExample(t)
	want := Default()
	cfg.Primary, cfg.Replicas, cfg.Schedule = want.Primary, want.Replicas, want.Schedule
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("example differs from Default():\n got %+v\nwant %+v", cfg, want)
	}
}

// Every settable key needs a "# Var: <ENV>" line and its YAML key (live or commented) in the
// example, and every "# Var:" line must name a settable key. A new config field without
// documentation fails here, and so does the documentation of a field that is gone.
func TestExampleDocumentsEveryKey(t *testing.T) {
	raw, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	table := map[string]leaf{}
	leaves(reflect.TypeFor[Config](), nil, nil, table)
	instance := map[string]leaf{}
	leaves(reflect.TypeFor[Instance](), nil, nil, instance)
	for env, l := range instance {
		table[strings.Replace(env, envPrefix, envPrefix+"REPLICAS_<N>_", 1)] = leaf{"replicas[N]." + l.yamlPath, l.index}
	}
	for env, l := range table {
		key := l.yamlPath[strings.LastIndexAny(l.yamlPath, ".")+1:]
		varLine := regexp.MustCompile(`(?m)^\s*# Var: ` + regexp.QuoteMeta(env) + `( \(.*)?$`)
		keyLine := regexp.MustCompile(`(?m)^\s*(- )?(# )?` + regexp.QuoteMeta(key) + `:`)
		if !varLine.MatchString(text) {
			t.Errorf("%s: no \"# Var: %s\" line in the example", l.yamlPath, env)
		}
		if !keyLine.MatchString(text) {
			t.Errorf("%s: no \"%s:\" line (live or commented) in the example", l.yamlPath, key)
		}
	}
	for _, m := range regexp.MustCompile(`(?m)^\s*# Var: (\S+)`).FindAllStringSubmatch(text, -1) {
		if _, ok := table[m[1]]; !ok {
			t.Errorf("\"# Var: %s\" in the example names no config key", m[1])
		}
	}
}
