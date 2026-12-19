package config

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

const envPrefix = "DOPPLER_"

var durationType = reflect.TypeFor[Duration]()

// replicaEnv matches DOPPLER_REPLICAS_<n>_<FIELD>.
var replicaEnv = regexp.MustCompile(`^DOPPLER_REPLICAS_(\d+)_(.+)$`)

// EnvName returns the environment variable for a YAML key path, such as
// ["sync","cnames","onChange"] -> "DOPPLER_SYNC_CNAMES_ON_CHANGE".
func EnvName(yamlPath []string) string {
	parts := make([]string, 0, len(yamlPath)+1)
	parts = append(parts, strings.TrimSuffix(envPrefix, "_"))
	for _, seg := range yamlPath {
		parts = append(parts, upperSnake(seg))
	}
	return strings.Join(parts, "_")
}

// upperSnake splits at lower-to-upper boundaries and keeps acronym runs together.
func upperSnake(s string) string {
	runes := []rune(s)
	var b strings.Builder
	for i, r := range runes {
		if i > 0 && unicode.IsUpper(r) && startsWord(runes, i) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToUpper(r))
	}
	return b.String()
}

func startsWord(runes []rune, i int) bool {
	prev := runes[i-1]
	if unicode.IsLower(prev) || unicode.IsDigit(prev) {
		return true
	}
	// An acronym followed by a word: "HTTPServer" splits before the S.
	return i+1 < len(runes) && unicode.IsLower(runes[i+1])
}

// leaf is a settable scalar field reachable by a YAML path.
type leaf struct {
	yamlPath string
	index    []int
}

// leaves maps an env suffix (the EnvName without the prefix) to the scalar fields of t.
// Slices are skipped; replicas are handled separately.
func leaves(t reflect.Type, path []string, prefix []int, out map[string]leaf) {
	for i := range t.NumField() {
		f := t.Field(i)
		name := strings.Split(f.Tag.Get("yaml"), ",")[0]
		if name == "" || name == "-" {
			continue
		}
		p := append(append([]string{}, path...), name)
		idx := append(append([]int{}, prefix...), i)
		switch {
		case f.Type == durationType:
			out[EnvName(p)] = leaf{strings.Join(p, "."), idx}
		case f.Type.Kind() == reflect.Struct:
			leaves(f.Type, p, idx, out)
		case f.Type.Kind() == reflect.Slice:
			continue
		default:
			out[EnvName(p)] = leaf{strings.Join(p, "."), idx}
		}
	}
}

// setScalar parses raw into the field according to its kind.
func setScalar(v reflect.Value, raw string) error {
	if v.Type() == durationType {
		d, err := parseDuration(raw)
		if err != nil {
			return err
		}
		v.SetInt(int64(d))
		return nil
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(raw)
		return nil
	case reflect.Bool:
		return setBool(v, raw)
	case reflect.Int:
		return setInt(v, raw)
	case reflect.Invalid, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128,
		reflect.Array, reflect.Chan, reflect.Func, reflect.Interface, reflect.Map,
		reflect.Pointer, reflect.Slice, reflect.Struct, reflect.UnsafePointer:
		return fmt.Errorf("unsupported field kind %s", v.Kind())
	}
	return fmt.Errorf("unsupported field kind %s", v.Kind())
}

func setBool(v reflect.Value, raw string) error {
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return fmt.Errorf("invalid bool %q: %w", raw, err)
	}
	v.SetBool(b)
	return nil
}

func setInt(v reflect.Value, raw string) error {
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("invalid integer %q: %w", raw, err)
	}
	v.SetInt(int64(n))
	return nil
}

// ignoredEnv reports whether a DOPPLER_* variable is known to be unrelated to configuration:
// DOPPLER_CONFIG and the Kubernetes service links of a Service named "doppler".
func ignoredEnv(name string) bool {
	return name == "DOPPLER_CONFIG" || name == "DOPPLER_PORT" ||
		strings.HasPrefix(name, "DOPPLER_PORT_") || strings.HasPrefix(name, "DOPPLER_SERVICE_")
}

type envVar struct {
	name, value string
}

type replicaVar struct {
	envVar
	index  int
	suffix string
}

// applyEnv applies every DOPPLER_* variable in environ to cfg.
func applyEnv(cfg *Config, environ []string) error {
	scalars := map[string]leaf{}
	leaves(reflect.TypeFor[Config](), nil, nil, scalars)
	instance := map[string]leaf{}
	leaves(reflect.TypeFor[Instance](), nil, nil, instance)

	var errs []error
	var replicas []replicaVar
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(name, envPrefix) || ignoredEnv(name) {
			continue
		}
		ev := envVar{name, value}
		if m := replicaEnv.FindStringSubmatch(name); m != nil {
			n, err := strconv.Atoi(m[1])
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: invalid replica index: %w", name, err))
				continue
			}
			replicas = append(replicas, replicaVar{ev, n, m[2]})
			continue
		}
		errs = append(errs, setLeaf(reflect.ValueOf(cfg).Elem(), scalars, ev))
	}
	errs = append(errs, applyReplicaEnv(cfg, instance, replicas)...)
	return errors.Join(errs...)
}

func setLeaf(root reflect.Value, table map[string]leaf, ev envVar) error {
	l, ok := table[ev.name]
	if !ok {
		return fmt.Errorf("%s: unknown environment variable", ev.name)
	}
	if err := setScalar(root.FieldByIndex(l.index), ev.value); err != nil {
		return fmt.Errorf("%s (%s): %w", ev.name, l.yamlPath, err)
	}
	return nil
}

func applyReplicaEnv(cfg *Config, table map[string]leaf, vars []replicaVar) []error {
	sort.SliceStable(vars, func(i, j int) bool { return vars[i].index < vars[j].index })
	var errs []error
	for _, rv := range vars {
		switch {
		case rv.index > len(cfg.Replicas):
			errs = append(errs, fmt.Errorf("%s: replica index %d leaves a gap (have %d replicas)",
				rv.name, rv.index, len(cfg.Replicas)))
			continue
		case rv.index == len(cfg.Replicas):
			cfg.Replicas = append(cfg.Replicas, Instance{})
		}
		l, ok := table[envPrefix+rv.suffix]
		if !ok {
			errs = append(errs, fmt.Errorf("%s: unknown environment variable", rv.name))
			continue
		}
		field := reflect.ValueOf(&cfg.Replicas[rv.index]).Elem()
		if err := setScalar(field.FieldByIndex(l.index), rv.value); err != nil {
			errs = append(errs, fmt.Errorf("%s (replicas[%d].%s): %w", rv.name, rv.index, l.yamlPath, err))
		}
	}
	return errs
}
