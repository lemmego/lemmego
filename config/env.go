package config

import (
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Env reads configuration from environment variables and collects every
// problem it meets instead of stopping at the first.
//
// A module builds its typed configuration from one: cache.ConfigFromEnv(env)
// reads CACHE_DRIVER, CACHE_TTL and the rest, and a variable that is set but
// unreadable is recorded — which variable, what it held, why it is wrong — and
// the reader returns its fallback so the build carries on. The application
// then reports the whole list at once, before anything is opened or dialled,
// rather than one panic per restart.
//
// Two rules hold for every reader:
//
//   - values are trimmed, and **an empty value is the same as an unset one**.
//     A stray FOO= line in .env gives FOO's default. Setting a variable to
//     empty therefore cannot override a non-empty default; that takes code (a
//     provider's Configure hook);
//   - a reader never panics. Parsing failures become problems, read back with
//     Err.
//
// An Env is safe for concurrent use. Scope and With return views over the
// same problem list, so every module's problems end up in one report.
type Env struct {
	lookup func(string) (string, bool)
	scope  string
	rep    *report
}

// report is the problem list shared by an Env and every view derived from it.
type report struct {
	mu       sync.Mutex
	problems []Problem
	index    map[problemKey]int
	sealed   bool
}

type problemKey struct{ key, value, reason string }

// ProcessEnv returns an Env over the process environment, as it stands after
// the package loaded .env (or .env.test under a test binary) and expanded its
// ${NAME} references.
//
// Each call starts a problem list of its own, so two applications in one
// process report only what they read. When the environment file exists but
// could not be parsed, that is the list's first problem: its variables are
// missing, and every problem after it may be a consequence.
func ProcessEnv() *Env {
	e := &Env{lookup: os.LookupEnv, rep: newReport()}
	if path, err := dotEnvLoadError(); err != nil {
		e.Record(Problem{Key: path, Reason: "could not be parsed, so none of its variables were loaded: " + err.Error()})
	}
	return e
}

// MapEnv returns an Env reading only values — the process environment is not
// consulted. It is for a test that wants an exact environment, and for
// building a module's configuration from a map.
func MapEnv(values map[string]string) *Env {
	copied := make(map[string]string, len(values))
	for key, value := range values {
		copied[key] = value
	}
	raw := func(key string) (string, bool) {
		value, ok := copied[key]
		return value, ok
	}
	return &Env{rep: newReport(), lookup: func(key string) (string, bool) {
		value, ok := copied[key]
		if !ok {
			return "", false
		}
		return expandEnvWith(value, raw, 0), true
	}}
}

func newReport() *report { return &report{index: make(map[problemKey]int)} }

// With returns an Env reading values first and e for everything else.
//
// It is an overlay, not a merge: a key present in values hides e's value for
// it, and a key mapped to "" is therefore unset whatever e holds — which is
// how a test removes a variable its machine happens to export. A value may
// name another variable as ${NAME}, resolved against the layered
// environment.
//
// The result shares e's problem list, so a problem the process environment
// already carries (an unparsable .env) is still reported.
func (e *Env) With(values map[string]string) *Env {
	if len(values) == 0 {
		return e
	}
	copied := make(map[string]string, len(values))
	for key, value := range values {
		copied[key] = value
	}
	base := e.lookup
	layered := func(key string) (string, bool) {
		if value, ok := copied[key]; ok {
			return value, true
		}
		return base(key)
	}
	return &Env{
		scope: e.scope,
		rep:   e.rep,
		lookup: func(key string) (string, bool) {
			if value, ok := copied[key]; ok {
				return expandEnvWith(value, layered, 0), true
			}
			return base(key)
		},
	}
}

// Scope returns a view of e whose problems are labelled name — the module
// reading them, as in [db] or [session]. It shares e's variables and
// problem list.
func (e *Env) Scope(name string) *Env {
	return &Env{lookup: e.lookup, scope: name, rep: e.rep}
}

// ScopeName is the label Scope gave this view, or "" for none.
func (e *Env) ScopeName() string { return e.scope }

// Lookup returns the trimmed value of key and whether it is set. An empty
// value is reported as unset.
func (e *Env) Lookup(key string) (string, bool) {
	if e == nil || e.lookup == nil {
		return "", false
	}
	value, ok := e.lookup(key)
	if !ok {
		return "", false
	}
	value = strings.TrimSpace(value)
	return value, value != ""
}

// Has reports whether key is set to something other than blank.
func (e *Env) Has(key string) bool {
	_, ok := e.Lookup(key)
	return ok
}

// String returns key's value, or fallback when it is unset.
func (e *Env) String(key, fallback string) string {
	if value, ok := e.Lookup(key); ok {
		return value
	}
	return fallback
}

// Int returns key as a whole number, or fallback when it is unset or
// unreadable (which is recorded).
func (e *Env) Int(key string, fallback int) int {
	return readValue(e, key, fallback, func(s string) (int, error) {
		n, err := strconv.Atoi(s)
		if err != nil {
			return 0, reasonError("not a whole number")
		}
		return n, nil
	})
}

// Int64 is Int for a 64-bit value.
func (e *Env) Int64(key string, fallback int64) int64 {
	return readValue(e, key, fallback, func(s string) (int64, error) {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return 0, reasonError("not a whole number")
		}
		return n, nil
	})
}

// Float returns key as a number, or fallback.
func (e *Env) Float(key string, fallback float64) float64 {
	return readValue(e, key, fallback, func(s string) (float64, error) {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, reasonError("not a number")
		}
		return f, nil
	})
}

// Bool returns key as a boolean, or fallback. It accepts what strconv.ParseBool
// does, plus yes/no and on/off, in any case.
func (e *Env) Bool(key string, fallback bool) bool {
	return readValue(e, key, fallback, parseBool)
}

func parseBool(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "yes", "on":
		return true, nil
	case "no", "off":
		return false, nil
	}
	b, err := strconv.ParseBool(s)
	if err != nil {
		return false, reasonError("not true or false")
	}
	return b, nil
}

// Duration returns key as a Go duration ("90s", "120m", "2h"), or fallback.
// A bare number is refused: it has no unit, and guessing one is how a
// timeout of 30 minutes becomes 30 nanoseconds. Use Value with Seconds, Hours
// or DurationOrMinutes for a variable whose number has a documented unit.
func (e *Env) Duration(key string, fallback time.Duration) time.Duration {
	return readValue(e, key, fallback, parseDuration)
}

func parseDuration(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, reasonError(`not a duration; use a unit, for example "120m"`)
	}
	return d, nil
}

// List returns key split on commas, each item trimmed and empty items
// dropped, or fallback when that leaves nothing.
func (e *Env) List(key string, fallback []string) []string {
	value, ok := e.Lookup(key)
	if !ok {
		return fallback
	}
	var items []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		return fallback
	}
	return items
}

// OneOf returns key's value when it is one of allowed (compared without
// regard to case, and returned as spelled in allowed), fallback when key is
// unset, and records a problem otherwise.
func (e *Env) OneOf(key, fallback string, allowed ...string) string {
	return readValue(e, key, fallback, func(s string) (string, error) {
		for _, candidate := range allowed {
			if strings.EqualFold(s, candidate) {
				return candidate, nil
			}
		}
		return "", reasonError("not one of " + strings.Join(allowed, ", "))
	})
}

// Require returns key's value, recording "required and not set" when it is
// unset or blank.
func (e *Env) Require(key string) string {
	value, ok := e.Lookup(key)
	if !ok {
		e.Problem(key, "required and not set")
	}
	return value
}

// Value reads key with parse, returning fallback when key is unset and
// recording a problem — reason parse's error — when parse fails.
//
// It is how a module reads a type the other readers do not cover:
//
//	ttl := env.Value("CACHE_TTL", 5*time.Minute, config.Seconds)
//
// The parsers in this package return errors written as that reason ("not a
// whole number of seconds"), and so should a module's own.
func (e *Env) Value[T any](key string, fallback T, parse func(string) (T, error)) T {
	return readValue(e, key, fallback, parse)
}

func readValue[T any](e *Env, key string, fallback T, parse func(string) (T, error)) T {
	value, ok := e.Lookup(key)
	if !ok {
		return fallback
	}
	parsed, err := parse(value)
	if err != nil {
		e.Problem(key, err.Error())
		return fallback
	}
	return parsed
}

// Problem records a problem with key — a rule that spans variables, say, or
// a value a reader accepted that the module cannot use. The value recorded
// is key's current value, redacted when key looks secret.
func (e *Env) Problem(key, reason string) {
	value := ""
	if key != "" {
		value, _ = e.Lookup(key)
	}
	e.Record(Problem{Key: key, Value: value, Reason: reason})
}

// Record adds p to the report. An empty Scope takes this view's label, and
// the value is redacted when the key looks secret, so a Problem never carries
// a secret whoever built it.
//
// A problem already recorded — the same key, value and reason — is not
// repeated: its scopes are merged instead, so REDIS_PORT read by the cache,
// the queue and the session appears once, labelled with all three.
//
// After Seal, problems are no longer collected (the report has been
// delivered); they are logged with slog.Error instead.
func (e *Env) Record(p Problem) {
	if e == nil || e.rep == nil {
		return
	}
	if p.Scope == "" {
		p.Scope = e.scope
	}
	p = p.redact()

	r := e.rep
	r.mu.Lock()
	if r.sealed {
		r.mu.Unlock()
		slog.Error("config: a setting needs fixing", "problem", p.line())
		return
	}
	defer r.mu.Unlock()
	k := problemKey{p.Key, p.Value, p.Reason}
	if i, ok := r.index[k]; ok {
		r.problems[i].Scope = mergeScopes(r.problems[i].Scope, p.Scope)
		return
	}
	r.index[k] = len(r.problems)
	r.problems = append(r.problems, p)
}

// Err returns the problems recorded so far, as Problems, or nil when there
// are none.
func (e *Env) Err() error {
	if e == nil || e.rep == nil {
		return nil
	}
	e.rep.mu.Lock()
	defer e.rep.mu.Unlock()
	if len(e.rep.problems) == 0 {
		return nil
	}
	return append(Problems(nil), e.rep.problems...)
}

// Seal ends collection: the report has been taken, and a problem met after
// this — a module reading a variable late, at request time — is logged with
// slog.Error rather than recorded where nobody will look. Reads still return
// values as before.
//
// The application seals its Env when its configure phase ends.
func (e *Env) Seal() {
	if e == nil || e.rep == nil {
		return
	}
	e.rep.mu.Lock()
	e.rep.sealed = true
	e.rep.mu.Unlock()
}

// Sealed reports whether Seal has been called on this Env or a view sharing
// its report.
func (e *Env) Sealed() bool {
	if e == nil || e.rep == nil {
		return false
	}
	e.rep.mu.Lock()
	defer e.rep.mu.Unlock()
	return e.rep.sealed
}

// mergeScopes adds scope to a comma-separated list, keeping first-seen order.
func mergeScopes(existing, scope string) string {
	if scope == "" {
		return existing
	}
	if existing == "" {
		return scope
	}
	for _, s := range strings.Split(existing, ", ") {
		if s == scope {
			return existing
		}
	}
	return existing + ", " + scope
}

// reasonError is a parse failure whose message is already the reason shown
// to a person.
type reasonError string

func (r reasonError) Error() string { return string(r) }

// expandEnvWith resolves ${NAME} references in value through lookup, following
// a reference to a value that holds references in turn to a fixed depth.
func expandEnvWith(value string, lookup func(string) (string, bool), depth int) string {
	if depth > 8 || !strings.Contains(value, "${") {
		return value
	}
	return envReference.ReplaceAllStringFunc(value, func(reference string) string {
		name := envReference.FindStringSubmatch(reference)[1]
		resolved, ok := lookup(name)
		if !ok {
			return reference
		}
		return expandEnvWith(resolved, lookup, depth+1)
	})
}
