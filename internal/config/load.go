package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v4"
)

const defaultConfigPath = "/etc/doppler/doppler.yaml"

// ResolvePath picks the config file: the flag value, then DOPPLER_CONFIG, then
// /etc/doppler/doppler.yaml if it exists, else "" (environment only).
func ResolvePath(flagValue string, getenv func(string) string, exists func(string) bool) string {
	if flagValue != "" {
		return flagValue
	}
	if v := getenv("DOPPLER_CONFIG"); v != "" {
		return v
	}
	if exists(defaultConfigPath) {
		return defaultConfigPath
	}
	return ""
}

// Load builds the configuration: defaults, then the YAML file at path (skipped when path is
// empty), then DOPPLER_* overrides from environ, then the *File secrets, then Validate.
// Resolved *File fields are cleared so the result holds each secret in exactly one place.
func Load(path string, environ []string) (Config, error) {
	cfg := Default()
	if path != "" {
		if err := decodeFile(path, &cfg); err != nil {
			return Config{}, err
		}
	}
	fromEnv, err := applyEnv(&cfg, environ)
	if err != nil {
		return Config{}, err
	}
	preferEnv(&cfg, fromEnv)
	if err := resolveFiles(&cfg); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func decodeFile(path string, cfg *Config) error {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("parse config %s: %w", path, err)
	}
	return nil
}

// secretRef points at an inline secret and the *File field that can supply it.
type secretRef struct {
	path     string
	inline   *Secret
	file     *string
	filePath string
}

func secretRefs(cfg *Config) []secretRef {
	refs := []secretRef{
		{"primary.password", &cfg.Primary.Password, &cfg.Primary.PasswordFile, "primary.passwordFile"},
		{"webhooks.success", &cfg.Webhooks.Success, &cfg.Webhooks.SuccessFile, "webhooks.successFile"},
		{"webhooks.failure", &cfg.Webhooks.Failure, &cfg.Webhooks.FailureFile, "webhooks.failureFile"},
	}
	for i := range cfg.Replicas {
		r := &cfg.Replicas[i]
		refs = append(refs, secretRef{
			fmt.Sprintf("replicas[%d].password", i), &r.Password,
			&r.PasswordFile, fmt.Sprintf("replicas[%d].passwordFile", i),
		})
	}
	return refs
}

// preferEnv makes the environment override the file for a secret and its *File twin as a pair:
// when the environment sets one of the two, the file's value for the other is dropped, so that
// DOPPLER_PRIMARY_PASSWORD_FILE replaces a password written in the file instead of clashing with
// it. Both set by the environment, or both by the file, stay a conflict for resolveFiles.
func preferEnv(cfg *Config, fromEnv map[string]bool) {
	for _, ref := range secretRefs(cfg) {
		inline, file := fromEnv[ref.path], fromEnv[ref.filePath]
		switch {
		case inline && !file:
			*ref.file = ""
		case file && !inline:
			*ref.inline = ""
		}
	}
}

// resolveFiles reads every set *File into its inline secret, trimming trailing CR/LF. A file with
// nothing but whitespace in it is an error, not an empty secret: an empty password would mean no
// authentication, and an empty webhook URL would silently turn its alerts off.
func resolveFiles(cfg *Config) error {
	var errs []error
	for _, ref := range secretRefs(cfg) {
		if *ref.file == "" {
			continue
		}
		if *ref.inline != "" {
			errs = append(errs, fmt.Errorf("%s and %s are mutually exclusive", ref.path, ref.filePath))
			continue
		}
		data, err := os.ReadFile(filepath.Clean(*ref.file))
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: read secret file: %w", ref.filePath, err))
			continue
		}
		if strings.TrimSpace(string(data)) == "" {
			errs = append(errs, fmt.Errorf("%s: file is empty", ref.filePath))
			continue
		}
		*ref.inline = Secret(strings.TrimRight(string(data), "\r\n"))
		*ref.file = ""
	}
	return errors.Join(errs...)
}
