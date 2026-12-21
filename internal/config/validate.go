package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/adhocore/gronx"
)

// Validate checks every rule that does not depend on the command being run.
func (c Config) Validate() error {
	var errs []error
	errs = append(errs, c.validateInstances()...)
	errs = append(errs, c.validateWebhooks()...)
	errs = append(errs, c.validateEnums()...)
	errs = append(errs, c.validateHTTP()...)
	errs = append(errs, c.validateSchedule()...)
	return errors.Join(errs...)
}

// ValidateServe is Validate plus the requirement of exactly one of interval and cron.
func (c Config) ValidateServe() error {
	var errs []error
	if err := c.Validate(); err != nil {
		errs = append(errs, err)
	}
	if c.Schedule.Interval == 0 && c.Schedule.Cron == "" {
		errs = append(errs, errors.New("schedule: serve requires schedule.interval or schedule.cron"))
	}
	return errors.Join(errs...)
}

func (c Config) validateInstances() []error {
	var errs []error
	errs = append(errs, validateInstance("primary", c.Primary)...)
	if len(c.Replicas) == 0 {
		errs = append(errs, errors.New("replicas: at least one replica is required"))
	}
	primaryKey := normalizeURL(c.Primary.URL)
	seen := map[string]int{}
	for i, r := range c.Replicas {
		path := fmt.Sprintf("replicas[%d]", i)
		errs = append(errs, validateInstance(path, r)...)
		key := normalizeURL(r.URL)
		if key == "" {
			continue
		}
		if key == primaryKey {
			errs = append(errs, fmt.Errorf("%s.url: replica equals primary", path))
		}
		if first, dup := seen[key]; dup {
			errs = append(errs, fmt.Errorf("%s.url: duplicate of replicas[%d].url", path, first))
		}
		seen[key] = i
	}
	return errs
}

func validateInstance(path string, in Instance) []error {
	var errs []error
	if in.URL == "" {
		errs = append(errs, fmt.Errorf("%s.url: required", path))
	} else if err := checkInstanceURL(in.URL); err != nil {
		errs = append(errs, fmt.Errorf("%s.url: %w", path, err))
	}
	if in.Password != "" && in.PasswordFile != "" {
		errs = append(errs, fmt.Errorf("%s.password and %s.passwordFile are mutually exclusive", path, path))
	}
	return errs
}

func (c Config) validateWebhooks() []error {
	var errs []error
	for _, w := range []struct {
		name   string
		url    Secret
		file   string
		fileKy string
	}{
		{"webhooks.success", c.Webhooks.Success, c.Webhooks.SuccessFile, "webhooks.successFile"},
		{"webhooks.failure", c.Webhooks.Failure, c.Webhooks.FailureFile, "webhooks.failureFile"},
	} {
		if w.url != "" && w.file != "" {
			errs = append(errs, fmt.Errorf("%s and %s are mutually exclusive", w.name, w.fileKy))
		}
		if w.url != "" {
			if err := checkHTTPURL(w.url.Reveal()); err != nil {
				// Webhook URLs embed tokens: never echo the value.
				errs = append(errs, fmt.Errorf("%s: not a valid http(s) URL", w.name))
			}
		}
	}
	return errs
}

func (c Config) validateEnums() []error {
	var errs []error
	switch c.Sync.CNAMEs.OnChange {
	case OnChangeRestart, OnChangeDefer:
	default:
		errs = append(errs, fmt.Errorf("sync.cnames.onChange: %q is not restart or defer", c.Sync.CNAMEs.OnChange))
	}
	switch c.Sync.AdLists.Gravity {
	case GravityNever, GravityOnChange:
	default:
		errs = append(errs, errors.New("sync.adlists.gravity: must be never or onChange"))
	}
	switch c.Log.Level {
	case LogLevelDebug, LogLevelInfo, LogLevelWarn, LogLevelError:
	default:
		errs = append(errs, fmt.Errorf("log.level: %q is not debug, info, warn or error", c.Log.Level))
	}
	switch c.Log.Format {
	case LogFormatText, LogFormatJSON:
	default:
		errs = append(errs, fmt.Errorf("log.format: %q is not text or json", c.Log.Format))
	}
	return errs
}

func (c Config) validateHTTP() []error {
	var errs []error
	if c.HTTP.Timeout <= 0 {
		errs = append(errs, errors.New("http.timeout: must be greater than 0"))
	}
	if c.HTTP.Retries < 0 {
		errs = append(errs, errors.New("http.retries: must be 0 or more"))
	}
	return errs
}

func (c Config) validateSchedule() []error {
	var errs []error
	if c.Schedule.Interval != 0 && c.Schedule.Cron != "" {
		errs = append(errs, errors.New("schedule.interval and schedule.cron are mutually exclusive"))
	}
	if c.Schedule.Interval != 0 && c.Schedule.Interval < Duration(1e9) {
		errs = append(errs, errors.New("schedule.interval: must be at least 1s"))
	}
	if c.Schedule.Cron != "" && !gronx.New().IsValid(c.Schedule.Cron) {
		errs = append(errs, fmt.Errorf("schedule.cron: %q is not a valid cron expression", c.Schedule.Cron))
	}
	return errs
}

// checkHTTPURL accepts an absolute http(s) URL with a host name. Its errors never repeat the URL,
// which may hold a token or a password.
func checkHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("not a valid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Hostname() == "" {
		return errors.New("must be an absolute http or https URL with a host")
	}
	return nil
}

// checkInstanceURL is checkHTTPURL without credentials: the Pi-hole client never sends a URL's
// username or password, so they would only leak into errors, the run report and validate's output.
func checkInstanceURL(raw string) error {
	if err := checkHTTPURL(raw); err != nil {
		return err
	}
	if u, err := url.Parse(raw); err == nil && u.User != nil {
		return errors.New("must not contain a username or password (use password/passwordFile)")
	}
	return nil
}

// normalizeURL lowercases scheme and host and trims trailing slashes from the path, so that
// "http://Pi.lan/" and "http://pi.lan" compare equal. Unparseable input yields "".
func normalizeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + strings.TrimRight(u.Path, "/")
}
