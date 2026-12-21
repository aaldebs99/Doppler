package config

import (
	"strings"
	"testing"
	"time"
)

func valid() Config {
	c := Default()
	c.Primary.URL = "http://pi0.lan"
	c.Replicas = []Instance{{URL: "http://pi1.lan"}, {URL: "https://pi2.lan:8443/pihole"}}
	return c
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Config)
		wantErr string // substring; "" means valid
	}{
		{"valid", func(*Config) {}, ""},
		{"no-auth instance allowed", func(c *Config) { c.Primary.Password = ""; c.Primary.PasswordFile = "" }, ""},
		{"primary url required", func(c *Config) { c.Primary.URL = "" }, "primary.url"},
		{"no replicas", func(c *Config) { c.Replicas = nil }, "replicas"},
		{"relative url", func(c *Config) { c.Primary.URL = "pi0.lan" }, "primary.url"},
		{"bad scheme", func(c *Config) { c.Replicas[0].URL = "ftp://pi1.lan" }, "replicas[0].url"},
		{"no host", func(c *Config) { c.Replicas[1].URL = "http://" }, "replicas[1].url"},
		{"port without hostname", func(c *Config) { c.Replicas[1].URL = "http://:8080" }, "replicas[1].url: must be an absolute http or https URL with a host"},
		{"primary credentials", func(c *Config) { c.Primary.URL = "http://admin:pw@pi0.lan" }, "primary.url: must not contain a username or password (use password/passwordFile)"},
		{"replica username", func(c *Config) { c.Replicas[0].URL = "http://admin@pi1.lan" }, "replicas[0].url: must not contain a username or password (use password/passwordFile)"},
		{"webhook without hostname", func(c *Config) { c.Webhooks.Success = "https://:443/ping" }, "webhooks.success: not a valid http(s) URL"},
		{"replica equals primary", func(c *Config) { c.Primary.URL = "http://Pi.lan/"; c.Replicas[0].URL = "http://pi.lan" }, "replica equals primary"},
		{"different port is different", func(c *Config) { c.Replicas[0].URL = "http://pi0.lan:8080" }, ""},
		{"duplicate replicas", func(c *Config) { c.Replicas[1].URL = "HTTP://PI1.lan/" }, "duplicate"},
		{"password and file", func(c *Config) { c.Replicas[0].Password = "a"; c.Replicas[0].PasswordFile = "/f" }, "replicas[0].password"},
		{"webhook url and file", func(c *Config) { c.Webhooks.Success = "http://h"; c.Webhooks.SuccessFile = "/f" }, "webhooks.successFile"},
		{"webhook scheme", func(c *Config) { c.Webhooks.Failure = "gopher://h/tok" }, "webhooks.failure"},
		{"bad onChange", func(c *Config) { c.Sync.CNAMEs.OnChange = "maybe" }, "sync.cnames.onChange"},
		{"gravity onChange", func(c *Config) { c.Sync.AdLists.Gravity = GravityOnChange }, ""},
		{"bad gravity", func(c *Config) { c.Sync.AdLists.Gravity = "sometimes" }, "sync.adlists.gravity"},
		{"bad level", func(c *Config) { c.Log.Level = "loud" }, "log.level"},
		{"bad format", func(c *Config) { c.Log.Format = "xml" }, "log.format"},
		{"timeout zero", func(c *Config) { c.HTTP.Timeout = 0 }, "http.timeout"},
		{"retries negative", func(c *Config) { c.HTTP.Retries = -1 }, "http.retries"},
		{"retries zero ok", func(c *Config) { c.HTTP.Retries = 0 }, ""},
		{"interval and cron", func(c *Config) { c.Schedule.Interval = Duration(time.Minute); c.Schedule.Cron = "* * * * *" }, "mutually exclusive"},
		{"interval too small", func(c *Config) { c.Schedule.Interval = Duration(time.Millisecond) }, "schedule.interval"},
		{"interval ok", func(c *Config) { c.Schedule.Interval = Duration(time.Second) }, ""},
		{"bad cron", func(c *Config) { c.Schedule.Cron = "not a cron" }, "schedule.cron"},
		{"good cron", func(c *Config) { c.Schedule.Cron = "*/10 * * * *" }, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := valid()
			tt.mutate(&c)
			err := c.Validate()
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("want error containing %q, got %v", tt.wantErr, err)
			}
		})
	}
}

func TestValidate_JoinsErrors(t *testing.T) {
	c := valid()
	c.Primary.URL = ""
	c.Log.Level = "loud"
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "primary.url") || !strings.Contains(err.Error(), "log.level") {
		t.Fatalf("got %v", err)
	}
}

func TestValidate_WebhookErrorDoesNotLeakToken(t *testing.T) {
	c := valid()
	c.Webhooks.Failure = "gopher://h/supersecrettoken"
	if err := c.Validate(); err == nil || strings.Contains(err.Error(), "supersecrettoken") {
		t.Fatalf("got %v", err)
	}
}

func TestValidateServe(t *testing.T) {
	c := valid()
	if err := c.ValidateServe(); err == nil || !strings.Contains(err.Error(), "schedule") {
		t.Fatalf("neither set: %v", err)
	}
	c.Schedule.Interval = Duration(time.Minute)
	if err := c.ValidateServe(); err != nil {
		t.Fatalf("interval: %v", err)
	}
	c.Schedule.Interval = 0
	c.Schedule.Cron = "*/10 * * * *"
	if err := c.ValidateServe(); err != nil {
		t.Fatalf("cron: %v", err)
	}
	c.Schedule.Interval = Duration(time.Minute)
	if err := c.ValidateServe(); err == nil {
		t.Fatal("both set must fail")
	}
}

// A password in an instance URL is never used for authentication, so it is rejected, and the
// error must not repeat it.
func TestValidate_URLCredentialsNotEchoed(t *testing.T) {
	c := valid()
	c.Primary.URL = "http://admin:url-secret-pw@pi0.lan"
	c.Replicas[1].URL = "https://admin:url-secret-pw@pi2.lan:8443/pihole"
	err := c.Validate()
	if err == nil {
		t.Fatal("want an error for credentials in the URLs")
	}
	for _, want := range []string{"primary.url: must not", "replicas[1].url: must not"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	for _, leak := range []string{"url-secret-pw", "admin", "pi0.lan", "pi2.lan"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error %q echoes %q", err, leak)
		}
	}
}
