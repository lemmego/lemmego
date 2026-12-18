// Package config provides configuration management for the Lemmego framework.
//
// Configuration belongs to an application, not to the process. A project
// describes its settings as functions returning M — conventionally
// internal/configs, with an All function composing one per area — and hands
// the result to app.WithConfig in main and to apptest.WithConfig in a test.
// The application keeps its own Configuration, and code reads it from there:
// a provider through the ProviderContext, a handler through c.Config(), and
// code holding only a context.Context through FromContext.
//
// The environment is the one thing that is process-wide, because it is: the
// package loads .env (or .env.test under a test binary) when it is first
// imported. Env reads it — ProcessEnv for the process, With for a per-app
// overlay — and collects every missing or unreadable variable as a Problem,
// so an application reports them all at once instead of panicking on the
// first. MustEnv, which panics, remains for configuration still written as M.
package config

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// M is a type alias for a map of string to any that provides
// type-safe accessor methods for configuration values with default value support.
type M map[string]any

// The accessors below return the value at key when it is present and of the
// expected type, the caller's default when one was given, and otherwise the
// zero value.
//
// Reading a key that is not there is the ordinary case for optional
// configuration — a feature the application did not enable — so it returns a
// zero rather than failing. Use Lookup when you need to tell an absent key
// from one holding a zero value.

func firstOr[T any](defaults []T) T {
	if len(defaults) > 0 {
		return defaults[0]
	}
	var zero T
	return zero
}

func (m M) String(key string, defaultVal ...string) string {
	if val, ok := m[key].(string); ok {
		return val
	}
	return firstOr(defaultVal)
}

func (m M) Int(key string, defaultVal ...int) int {
	if val, ok := m[key].(int); ok {
		return val
	}
	return firstOr(defaultVal)
}

func (m M) Int64(key string, defaultVal ...int64) int64 {
	if val, ok := m[key].(int64); ok {
		return val
	}
	return firstOr(defaultVal)
}

func (m M) Bool(key string, defaultVal ...bool) bool {
	if val, ok := m[key].(bool); ok {
		return val
	}
	return firstOr(defaultVal)
}

func (m M) Float64(key string, defaultVal ...float64) float64 {
	if val, ok := m[key].(float64); ok {
		return val
	}
	return firstOr(defaultVal)
}

func (m M) Duration(key string, defaultVal ...time.Duration) time.Duration {
	if val, ok := m[key].(time.Duration); ok {
		return val
	}
	return firstOr(defaultVal)
}

func (m M) Time(key string, defaultVal ...time.Time) time.Time {
	if val, ok := m[key].(time.Time); ok {
		return val
	}
	return firstOr(defaultVal)
}

// Lookup returns a value at key, traversing nested M and map[string]any values.
// It never panics when a path is missing or encounters a non-map value.
func (m M) Lookup(key string) (any, bool) {
	return lookup(m, strings.Split(key, "."))
}

// LookupAs returns a value at key asserted to T without panicking on a
// missing key or type mismatch.
func (m M) LookupAs[T any](key string) (T, bool) {
	value, ok := m.Lookup(key)
	if !ok {
		var zero T
		return zero, false
	}
	result, ok := value.(T)
	return result, ok
}

// Lookup returns a typed value at key without panicking on missing or mismatched values.
func Lookup[T any](m M, key string) (T, bool) {
	value, ok := m.Lookup(key)
	if !ok {
		var zero T
		return zero, false
	}
	result, ok := value.(T)
	return result, ok
}

// Configuration is one application's settings: the map an application was
// configured with, read by dotted key.
//
// There is no package-level configuration. Each application owns one,
// filled from the config.M it was given (app.WithConfig), and everything that
// needs a setting reads it from that application — a provider from the
// ProviderContext it is handed, a handler from c.Config(), and code holding
// only a context.Context (a model hook, a job, a command) from FromContext.
// Two applications in one process, which is what a parallel test suite is,
// therefore never see each other's values.
//
// Reads are by dotted path: Get("sql.connections.main.host") walks nested M
// and map[string]any values. The typed readers return the value when it is
// present and of the expected type, the caller's fallback when one was given,
// and otherwise the zero value — the same rules as the accessors on M.
type Configuration interface {
	// Get returns the value at key, or fallback[0] when it is absent or nil.
	Get(key string, fallback ...any) any
	// Lookup returns the value at key and whether it is present, telling an
	// absent key from one that holds a zero value.
	Lookup(key string) (any, bool)
	// String, Int, Bool and Duration read a typed value at key.
	String(key string, fallback ...string) string
	Int(key string, fallback ...int) int
	Bool(key string, fallback ...bool) bool
	Duration(key string, fallback ...time.Duration) time.Duration
	// Section returns the map at key as an M, or an empty M when there is
	// none, so its own accessors can be used: Section("app").String("name").
	// It is the stored map, not a copy; read it, do not write to it.
	Section(key string) M
	// GetAll returns a deep copy of every value.
	GetAll() M
	// Set writes one value, creating intermediate maps for a dotted key.
	Set(key string, value any)
	// SetConfigMap replaces every value with a deep copy of cm.
	SetConfigMap(cm M)
}

// config is the Configuration implementation: a nested map behind a lock.
type config struct {
	mu sync.RWMutex
	m  M
}

// newConfig initializes and returns a new config instance.
func newConfig() *config {
	return &config{m: make(M)}
}

// New returns a configuration of its own, holding a deep copy of each map in
// initial merged in order (a later map's top-level keys win).
//
// It is what an application is built with, and what a test reaches for to
// hand code a configuration without booting one:
//
//	cfg := config.New(config.M{"app": config.M{"test_mode": true}})
//	ctx := config.NewContext(context.Background(), cfg)
func New(initial ...M) Configuration {
	c := newConfig()
	for _, m := range initial {
		for key, value := range m {
			c.m[key] = deepCopyValue(value)
		}
	}
	return c
}

// SetConfigMap sets or replaces the entire configuration map
func (c *config) SetConfigMap(cm M) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m = deepCopy(cm)
}

// Set sets a configuration value, supporting nested keys
func (c *config) Set(key string, value any) {
	c.mu.Lock()
	defer c.mu.Unlock()

	keys := strings.Split(key, ".")
	c.setRecursive(keys, value, 0)
}

func (c *config) setRecursive(keys []string, value any, depth int) {
	if len(keys) == 1 {
		c.m[keys[0]] = value
	} else {
		var subConfig M
		switch current := c.m[keys[0]].(type) {
		case M:
			subConfig = current
		case map[string]any:
			subConfig = M(current)
			c.m[keys[0]] = subConfig
		default:
			c.m[keys[0]] = make(M)
			subConfig = c.m[keys[0]].(M)
		}
		(&config{m: subConfig}).setRecursive(keys[1:], value, depth+1)
	}
}

// Get retrieves a configuration value with optional fallback
func (c *config) Get(key string, fallback ...any) any {
	value, _ := c.Lookup(key)
	if value == nil && len(fallback) > 0 {
		return fallback[0]
	}
	return value
}

// Lookup returns the value at key and whether it is present.
func (c *config) Lookup(key string) (any, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return lookup(c.m, strings.Split(key, "."))
}

func (c *config) String(key string, fallback ...string) string {
	return typed(c, key, fallback)
}

func (c *config) Int(key string, fallback ...int) int {
	return typed(c, key, fallback)
}

func (c *config) Bool(key string, fallback ...bool) bool {
	return typed(c, key, fallback)
}

func (c *config) Duration(key string, fallback ...time.Duration) time.Duration {
	return typed(c, key, fallback)
}

func (c *config) Section(key string) M {
	value, _ := c.Lookup(key)
	switch section := value.(type) {
	case M:
		return section
	case map[string]any:
		return M(section)
	}
	return M{}
}

func typed[T any](c *config, key string, fallback []T) T {
	if value, ok := c.Lookup(key); ok {
		if result, ok := value.(T); ok {
			return result
		}
	}
	return firstOr(fallback)
}

func lookup(current map[string]any, keys []string) (any, bool) {
	if len(keys) == 0 {
		return nil, false
	}
	value, ok := current[keys[0]]
	if !ok || len(keys) == 1 {
		return value, ok
	}
	switch next := value.(type) {
	case M:
		return lookup(next, keys[1:])
	case map[string]any:
		return lookup(next, keys[1:])
	default:
		return nil, false
	}
}

// GetAll returns a deep copy of all configurations
func (c *config) GetAll() M {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return deepCopy(c.m)
}

// Clone returns a deep copy of m, so a caller can change the copy without
// reaching into maps somebody else still holds.
func (m M) Clone() M {
	if m == nil {
		return nil
	}
	return deepCopy(m)
}

// deepCopy creates a deep copy of the configuration map
func deepCopy(in M) M {
	out := make(M)
	for k, v := range in {
		out[k] = deepCopyValue(v)
	}
	return out
}

func deepCopyValue(value any) any {
	switch value := value.(type) {
	case M:
		return deepCopy(value)
	case map[string]any:
		return deepCopy(M(value))
	case []any:
		copy := make([]any, len(value))
		for i, item := range value {
			copy[i] = deepCopyValue(item)
		}
		return copy
	default:
		return value
	}
}

// MustEnv reads an environment variable and converts it to the type of
// fallback, or panics.
//
// Panicking is deliberate: a variable that is set but unreadable is a mistake,
// and quietly using the fallback would hide it. But these calls run from a
// project's config functions (configs.All and the functions it composes),
// at the top of main and before logging is configured, so the message has to carry everything needed to fix
// the problem on its own — which variable, what it held, and what was
// expected.
func MustEnv[T any](key string, fallback T) T {
	value, exists := os.LookupEnv(key)
	if !exists {
		return fallback
	}

	var result T
	var err error

	switch any(fallback).(type) {
	case int:
		var i int
		i, err = strconv.Atoi(value)
		result = any(i).(T)
	case float64:
		var f float64
		f, err = strconv.ParseFloat(value, 64)
		result = any(f).(T)
	case bool:
		var b bool
		b, err = strconv.ParseBool(value)
		result = any(b).(T)
	case time.Duration:
		var d time.Duration
		d, err = time.ParseDuration(value)
		result = any(d).(T)
	case http.SameSite:
		var sameSite http.SameSite
		sameSite, err = parseSameSite(value)
		result = any(sameSite).(T)
	case string:
		result = any(value).(T)
	default:
		panic(fmt.Sprintf(
			"config: %s cannot be read as %T; MustEnv supports string, int, float64, bool, time.Duration and http.SameSite",
			key, fallback))
	}

	if err != nil {
		panic(fmt.Sprintf("config: %s is set to %q, which is not a valid %T (%v)%s",
			key, value, fallback, err, hintFor(fallback)))
	}

	return result
}

// hintFor adds the example that turns a parse error into an obvious fix. A
// duration is the one people get wrong: a plain number looks reasonable and is
// not, and the underlying error says so in units nobody is thinking about.
func hintFor(fallback any) string {
	switch fallback.(type) {
	case time.Duration:
		return `; durations need a unit, for example "120m" or "2h"`
	case bool:
		return `; use true or false`
	case http.SameSite:
		return "; use lax, strict or none"
	}
	return ""
}

func parseSameSite(value string) (http.SameSite, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "default", "0", "1":
		return http.SameSiteDefaultMode, nil
	case "lax", "2":
		return http.SameSiteLaxMode, nil
	case "strict", "3":
		return http.SameSiteStrictMode, nil
	case "none", "4":
		return http.SameSiteNoneMode, nil
	default:
		return http.SameSiteDefaultMode, fmt.Errorf("invalid SameSite value %q", value)
	}
}
