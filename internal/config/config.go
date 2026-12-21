// Package config loads, overrides, validates and redacts Doppler's configuration.
package config

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

// redacted is what every rendering of a non-empty Secret shows.
const redacted = "[redacted]"

// OnChange selects what happens after CNAME records change on a replica.
type OnChange string

// The CNAME change policies.
const (
	OnChangeRestart OnChange = "restart"
	OnChangeDefer   OnChange = "defer"
)

// GravityMode selects whether a replica rebuilds gravity after its adlists changed.
type GravityMode string

// The gravity modes.
const (
	GravityNever    GravityMode = "never"
	GravityOnChange GravityMode = "onChange"
)

// LogLevel is the minimum severity that is logged.
type LogLevel string

// The log levels.
const (
	LogLevelDebug LogLevel = "debug"
	LogLevelInfo  LogLevel = "info"
	LogLevelWarn  LogLevel = "warn"
	LogLevelError LogLevel = "error"
)

// LogFormat is the log output encoding.
type LogFormat string

// The log formats.
const (
	LogFormatText LogFormat = "text"
	LogFormatJSON LogFormat = "json"
)

// Config is the whole Doppler configuration.
type Config struct {
	Primary  Instance   `yaml:"primary"`
	Replicas []Instance `yaml:"replicas"`
	Schedule Schedule   `yaml:"schedule"`
	Sync     Sync       `yaml:"sync"`
	Prune    Prune      `yaml:"prune"`
	DryRun   bool       `yaml:"dryRun"`
	HTTP     HTTP       `yaml:"http"`
	Log      Log        `yaml:"log"`
	Webhooks Webhooks   `yaml:"webhooks"`
	Health   Health     `yaml:"health"`
}

// Instance is one Pi-hole. An empty password and passwordFile means no authentication.
type Instance struct {
	URL          string `yaml:"url"`
	Password     Secret `yaml:"password"`
	PasswordFile string `yaml:"passwordFile"`
}

// Schedule is how serve repeats runs: an interval or a cron expression, never both.
type Schedule struct {
	Interval Duration `yaml:"interval"`
	Cron     string   `yaml:"cron"`
}

// Sync selects the categories to sync.
type Sync struct {
	Domains  bool       `yaml:"domains"`
	Groups   bool       `yaml:"groups"`
	DNSHosts bool       `yaml:"dnsHosts"`
	CNAMEs   CNAMESync  `yaml:"cnames"`
	AdLists  AdListSync `yaml:"adlists"`
	Clients  bool       `yaml:"clients"`
}

// AdListSync configures adlist syncing.
type AdListSync struct {
	Enabled bool        `yaml:"enabled"`
	Gravity GravityMode `yaml:"gravity"`
}

// CNAMESync configures CNAME record syncing.
type CNAMESync struct {
	Enabled  bool     `yaml:"enabled"`
	OnChange OnChange `yaml:"onChange"`
}

// Prune configures deletion of replica entries absent on the primary.
type Prune struct {
	Enabled           bool `yaml:"enabled"`
	AllowEmptyPrimary bool `yaml:"allowEmptyPrimary"`
}

// HTTP configures the Pi-hole API client.
type HTTP struct {
	Timeout       Duration `yaml:"timeout"`
	Retries       int      `yaml:"retries"`
	TLSSkipVerify bool     `yaml:"tlsSkipVerify"`
}

// Log configures logging.
type Log struct {
	Level  LogLevel  `yaml:"level"`
	Format LogFormat `yaml:"format"`
}

// Webhooks are the optional run notifications. The URLs embed tokens, so they are secrets.
type Webhooks struct {
	Success     Secret `yaml:"success"`
	SuccessFile string `yaml:"successFile"`
	Failure     Secret `yaml:"failure"`
	FailureFile string `yaml:"failureFile"`
}

// Health configures the serve-mode health endpoint.
type Health struct {
	Listen string `yaml:"listen"`
}

// Default returns the configuration used when nothing else is set.
func Default() Config {
	return Config{
		Sync: Sync{
			Domains:  true,
			Groups:   true,
			DNSHosts: true,
			CNAMEs:   CNAMESync{Enabled: true, OnChange: OnChangeRestart},
			AdLists:  AdListSync{Enabled: true, Gravity: GravityNever},
			Clients:  true,
		},
		Prune:  Prune{Enabled: true},
		HTTP:   HTTP{Timeout: Duration(10 * time.Second), Retries: 3},
		Log:    Log{Level: LogLevelInfo, Format: LogFormatText},
		Health: Health{Listen: ":8080"},
	}
}

// Secret is a string that never renders itself; only Reveal returns the raw value.
type Secret string

// Reveal returns the raw secret.
func (s Secret) Reveal() string { return string(s) }

func (s Secret) masked() string {
	if s == "" {
		return ""
	}
	return redacted
}

// String redacts the secret.
func (s Secret) String() string { return s.masked() }

// GoString redacts the secret for %#v.
func (s Secret) GoString() string { return fmt.Sprintf("%q", s.masked()) }

// MarshalYAML redacts the secret.
func (s Secret) MarshalYAML() (any, error) { return s.masked(), nil }

// MarshalJSON redacts the secret.
func (s Secret) MarshalJSON() ([]byte, error) { return json.Marshal(s.masked()) }

// LogValue redacts the secret for slog.
func (s Secret) LogValue() slog.Value { return slog.StringValue(s.masked()) }

// Duration is a time.Duration that reads and writes Go duration strings such as "10s".
type Duration time.Duration

// Std returns the value as a time.Duration.
func (d Duration) Std() time.Duration { return time.Duration(d) }

// String formats the duration like time.Duration does.
func (d Duration) String() string { return time.Duration(d).String() }

// MarshalYAML writes the duration as a string.
func (d Duration) MarshalYAML() (any, error) { return d.String(), nil }

// UnmarshalYAML parses a duration string.
func (d *Duration) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: duration must be a string such as \"10s\"", node.Line)
	}
	parsed, err := parseDuration(node.Value)
	if err != nil {
		return fmt.Errorf("line %d: %w", node.Line, err)
	}
	*d = parsed
	return nil
}

func parseDuration(s string) (Duration, error) {
	parsed, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q: %w", s, err)
	}
	return Duration(parsed), nil
}
