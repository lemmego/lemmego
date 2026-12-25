package tasker

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
)

// JobFactory makes the empty job a worker decodes a row's payload into.
type JobFactory func() Job

var (
	globalMiddlewares []JobMiddleware
	middlewareMu      sync.RWMutex

	dispatchMiddlewares []DispatchMiddleware
	dispatchMu          sync.RWMutex
)

// ErrUnregisteredJob is returned by a dispatch whose job type was never
// registered, and by a worker handed a row whose kind no registration
// answers to.
var ErrUnregisteredJob = errors.New("tasker: job type is not registered")

// jobRegistry says which kind a job type is written with, and which factory
// a kind is read back with.
//
// It is filled at init — by the Register[J] calls a project's generated
// jobs_gen.go makes, and by RegisterJob — and read on every dispatch and
// every job a worker runs. Each change publishes a new table through an
// atomic pointer, so a reader takes no lock and copies nothing; a write
// copies the maps, which costs microseconds for a project's tens of job
// types and happens at boot.
type jobRegistry struct {
	// byType is the kind each registered type is dispatched with.
	byType map[reflect.Type]typeKinds
	// byKind is every kind a registration names: each Register[J] kind and
	// each RegisterJob name.
	byKind map[string]kindEntry
	// legacy is each Register[J] type's v0.7 kind — fmt.Sprintf("%T"),
	// "*jobs.SendDigest" — so rows queued before the upgrade still run. A
	// name two types share is ambiguous and resolves to neither.
	legacy map[string]legacyEntry
}

type typeKinds struct {
	kind string
	// legacy is the type's v0.7 kind when no other registered type shares
	// it, for a manager told to write legacy kinds; empty otherwise.
	legacy string
	// typed is set when Register[J] chose the kind, rather than a
	// RegisterJob name learned from its factory.
	typed bool
}

type kindEntry struct {
	factory JobFactory
	typ     reflect.Type // nil when a RegisterJob factory could not be probed
}

type legacyEntry struct {
	kindEntry
	ambiguous reflect.Type // a second type with the same v0.7 kind, if any
}

var (
	registryMu sync.Mutex // serialises writers; readers load registry
	registry   atomic.Pointer[jobRegistry]
)

func init() {
	registry.Store(&jobRegistry{
		byType: map[reflect.Type]typeKinds{},
		byKind: map[string]kindEntry{},
		legacy: map[string]legacyEntry{},
	})
}

// update publishes a copy of the registry changed by fn.
func update(fn func(r *jobRegistry)) {
	registryMu.Lock()
	defer registryMu.Unlock()
	cur := registry.Load()
	next := &jobRegistry{
		byType: maps.Clone(cur.byType),
		byKind: maps.Clone(cur.byKind),
		legacy: maps.Clone(cur.legacy),
	}
	fn(next)
	registry.Store(next)
}

// RegisterOption changes how Register registers a job type.
type RegisterOption func(*registration)

type registration struct {
	kind    string
	factory JobFactory
}

// Kind registers the job type under name instead of its import path and
// type name. Use it to keep a kind stable across a rename or a move to
// another package: rows already queued carry the old one.
func Kind(name string) RegisterOption {
	return func(r *registration) { r.kind = name }
}

// WithFactory makes each job a worker decodes with f rather than new(T), so
// a job can start with fields its payload does not carry. f must make the
// registered type.
func WithFactory[J Job](f func() J) RegisterOption {
	return func(r *registration) {
		if f != nil {
			r.factory = func() Job { return f() }
		}
	}
}

// Kinded is a job that names its own kind: Register uses JobKind in place
// of the type's import path and name. JobKind is called on the zero value
// (a nil pointer, for a pointer job), so it must return a constant.
type Kinded interface {
	JobKind() string
}

// Register registers the job type J and returns the kind it is dispatched
// with: J's import path and type name — "example.com/app/internal/jobs.SendDigest"
// for *jobs.SendDigest — unless J has a JobKind method or the Kind option
// names another.
//
// A project's jobs_gen.go, written by `lemmego generate jobs`, calls it from
// init for every job type in internal/jobs, so a job is registered in every
// process that can dispatch it. J is normally a pointer to a struct; a
// worker decodes each row into a new one.
//
// A row queued by v0.7, whose kind was fmt.Sprintf("%T", job), is read back
// as J too, through v0.8.x; v0.9 removes those aliases. Registering a type
// again changes nothing. Register panics when J is not a named type, or when
// its kind is already another type's: either is a mistake made at init that
// would otherwise run the wrong job.
func Register[J Job](opts ...RegisterOption) string {
	return registerType(reflect.TypeFor[J](), opts)
}

func registerType(t reflect.Type, opts []RegisterOption) string {
	named := t
	if named.Kind() == reflect.Pointer {
		named = named.Elem()
	}
	if named.Name() == "" {
		panic(fmt.Sprintf("tasker: Register[%s]: a job type must be a named type", t))
	}
	var reg registration
	for _, opt := range opts {
		if opt != nil {
			opt(&reg)
		}
	}
	kind := reg.kind
	if kind == "" {
		if k, ok := reflect.Zero(t).Interface().(Kinded); ok {
			kind = jobKindOf(k)
		}
	}
	if kind == "" {
		kind = named.PkgPath() + "." + named.Name()
	}
	factory := reg.factory
	if factory == nil {
		factory = newFactory(t)
	} else if made, ok := probeFactory(factory); ok && made != t {
		panic(fmt.Sprintf("tasker: Register[%s]: the WithFactory function makes %s", t, made))
	}
	legacy := t.String() // what fmt's %T gave v0.7

	update(func(r *jobRegistry) {
		if existing, ok := r.byKind[kind]; ok && existing.typ != nil && existing.typ != t {
			panic(fmt.Sprintf("tasker: kind %q is registered for both %s and %s; give one of them queue.Kind(...)", kind, existing.typ, t))
		}
		if prior, ok := r.byType[t]; ok && prior.typed && prior.kind != kind {
			panic(fmt.Sprintf("tasker: %s is registered as both %q and %q", t, prior.kind, kind))
		}
		r.byKind[kind] = kindEntry{factory: factory, typ: t}

		writeLegacy := legacy
		if kind != legacy {
			e, aliased := r.legacy[legacy]
			named, byName := r.byKind[legacy]
			switch {
			case aliased && e.typ != t:
				// Two types v0.7 could not tell apart: a row with this kind
				// could be either, so it resolves to neither.
				e.ambiguous = t
				r.legacy[legacy] = e
				writeLegacy = ""
				if other, ok := r.byType[e.typ]; ok {
					other.legacy = ""
					r.byType[e.typ] = other
				}
			case byName && named.typ != t:
				// Another type is registered under this name by hand; it
				// keeps it, and this type never writes it.
				writeLegacy = ""
			default:
				r.legacy[legacy] = legacyEntry{kindEntry: kindEntry{factory: factory, typ: t}}
			}
		}
		k := typeKinds{kind: kind, legacy: writeLegacy, typed: true}
		r.byType[t] = k
		// A value of the struct dispatches as the pointer does, when the
		// struct has the method set too.
		if t.Kind() == reflect.Pointer && t.Elem().Implements(jobType) {
			if _, ok := r.byType[t.Elem()]; !ok {
				r.byType[t.Elem()] = k
			}
		}
	})
	return kind
}

var jobType = reflect.TypeFor[Job]()

func jobKindOf(k Kinded) (kind string) {
	defer func() {
		if recover() != nil {
			kind = ""
		}
	}()
	return k.JobKind()
}

// newFactory makes a new zero job of type t for each row.
func newFactory(t reflect.Type) JobFactory {
	if t.Kind() == reflect.Pointer {
		elem := t.Elem()
		return func() Job { return reflect.New(elem).Interface().(Job) }
	}
	// A value job decodes through a pointer to it, which has its methods
	// too.
	if reflect.PointerTo(t).Implements(jobType) {
		return func() Job { return reflect.New(t).Interface().(Job) }
	}
	panic(fmt.Sprintf("tasker: Register[%s]: a worker decodes into a pointer, and *%s is not a Job", t, t))
}

// probeFactory calls factory once to learn the type it makes. A factory that
// panics or returns nil teaches nothing.
func probeFactory(factory JobFactory) (t reflect.Type, ok bool) {
	defer func() {
		if recover() != nil {
			t, ok = nil, false
		}
	}()
	job := factory()
	if job == nil {
		return nil, false
	}
	return reflect.TypeOf(job), true
}

// RegisterJob registers factory under name: a row of that kind is decoded
// into what factory returns.
//
// It is the escape hatch, and how v0.7 registered every job —
// queue.RegisterJob(fmt.Sprintf("%T", (*X)(nil)), factory) keeps working
// unchanged. RegisterJob calls factory once to learn the type it makes, and
// a job of that type is then dispatched with name, so a type registered only
// this way keeps writing its v0.7 kind and workers of either version run it.
// When one type is registered under several names, the one equal to its %T
// is written, or else the first; a Register[J] registration of the same type
// decides over every name.
func RegisterJob(name string, factory JobFactory) {
	if factory == nil {
		return
	}
	t, probed := probeFactory(factory)
	update(func(r *jobRegistry) {
		r.byKind[name] = kindEntry{factory: factory, typ: t}
		if !probed {
			return
		}
		prior, ok := r.byType[t]
		switch {
		case ok && prior.typed:
			// The type's own registration decides how it is written.
		case !ok || (name == t.String() && prior.kind != name):
			r.byType[t] = typeKinds{kind: name, legacy: name}
		}
	})
}

// GetRegisteredJob returns the factory for a row of the given kind: a
// Register[J] kind, a RegisterJob name, or a Register[J] type's v0.7 kind.
func GetRegisteredJob(name string) (JobFactory, bool) {
	f, err := resolveKind(name)
	return f, err == nil
}

// resolveKind is the factory for kind, or an error saying why there is none.
func resolveKind(kind string) (JobFactory, error) {
	r := registry.Load()
	if e, ok := r.byKind[kind]; ok {
		return e.factory, nil
	}
	if e, ok := r.legacy[kind]; ok {
		if e.ambiguous != nil {
			return nil, fmt.Errorf("%w: %q is the v0.7 kind of both %s and %s, so a row queued by v0.7 cannot be told apart; "+
				"drain the v0.7 rows before deploying, or register one of the two with queue.RegisterJob(%q, …)",
				ErrUnregisteredJob, kind, e.typ, e.ambiguous, kind)
		}
		return e.factory, nil
	}
	return nil, fmt.Errorf("%w: no job is registered for kind %q; register its type with queue.Register[*T]() "+
		"(`lemmego generate jobs` writes it for internal/jobs) in every process that runs jobs", ErrUnregisteredJob, kind)
}

// ListRegisteredJobs returns every kind a registration names, sorted: each
// Register[J] kind and each RegisterJob name, without the v0.7 aliases.
func ListRegisteredJobs() []string {
	return slices.Sorted(maps.Keys(registry.Load().byKind))
}

// KindOf returns the kind job is dispatched with, and whether its type is
// registered.
func KindOf(job Job) (string, bool) {
	if job == nil {
		return "", false
	}
	k, ok := registry.Load().byType[reflect.TypeOf(job)]
	return k.kind, ok
}

// KindsFor returns the kind a job of type J is dispatched with and, when it
// differs and no other registered type shares it, its v0.7 kind, which a
// manager writing legacy kinds uses. ok is false when J is not registered.
// A test double reading recorded rows matches both.
func KindsFor[J Job]() (kind, legacy string, ok bool) {
	k, ok := registry.Load().byType[reflect.TypeFor[J]()]
	if !ok {
		return "", "", false
	}
	if k.legacy == k.kind {
		return k.kind, "", true
	}
	return k.kind, k.legacy, true
}

// Registered reports whether the job type J is registered, by Register or
// by a RegisterJob factory that makes it.
func Registered[J Job]() bool {
	_, ok := registry.Load().byType[reflect.TypeFor[J]()]
	return ok
}

// dispatchKind is the kind a dispatched job is written with.
//
// One atomic load, reflect.TypeOf — the job's type word, which allocates
// nothing — and a map lookup. v0.7 formatted fmt.Sprintf("%T") here on
// every dispatch.
func dispatchKind(job Job, legacy bool) (string, error) {
	if job == nil {
		return "", fmt.Errorf("%w: dispatching a nil job", ErrUnregisteredJob)
	}
	k, ok := registry.Load().byType[reflect.TypeOf(job)]
	if !ok {
		return learnKind(job)
	}
	if legacy && k.legacy != "" {
		return k.legacy, nil
	}
	return k.kind, nil
}

// learnKind is the slow path for a type the registry has no entry for. A
// RegisterJob factory that could not be probed still names its type by %T,
// as v0.7 did; found that way, the type is remembered, so this runs once.
func learnKind(job Job) (string, error) {
	t := reflect.TypeOf(job)
	name := t.String()
	if _, ok := registry.Load().byKind[name]; ok {
		update(func(r *jobRegistry) {
			if _, ok := r.byType[t]; !ok {
				r.byType[t] = typeKinds{kind: name, legacy: name}
			}
		})
		return name, nil
	}
	return "", fmt.Errorf("%w: %s; add queue.Register[%s]() — `lemmego generate jobs` writes it for the types in internal/jobs — "+
		"or queue.RegisterJob for a job built by a factory of your own", ErrUnregisteredJob, t, t)
}

func AddGlobalMiddleware(mw JobMiddleware) {
	middlewareMu.Lock()
	defer middlewareMu.Unlock()
	globalMiddlewares = append(globalMiddlewares, mw)
}

func SetGlobalMiddlewares(mws []JobMiddleware) {
	middlewareMu.Lock()
	defer middlewareMu.Unlock()
	globalMiddlewares = mws
}

func GetGlobalMiddlewares() []JobMiddleware {
	middlewareMu.RLock()
	defer middlewareMu.RUnlock()
	mws := make([]JobMiddleware, len(globalMiddlewares))
	copy(mws, globalMiddlewares)
	return mws
}

// AddDispatchMiddleware installs a middleware around every enqueue, for the
// whole process. Additive, like AddGlobalMiddleware.
//
// Process-wide rather than per-Manager, matching the execution side, because
// an observer wants every enqueue including the ones made through
// tasker.Global(). The cost is that it is global state a test can leave
// behind, which is what SetDispatchMiddlewares(nil) is for.
func AddDispatchMiddleware(mw DispatchMiddleware) {
	if mw == nil {
		return
	}
	dispatchMu.Lock()
	defer dispatchMu.Unlock()
	dispatchMiddlewares = append(dispatchMiddlewares, mw)
}

// SetDispatchMiddlewares replaces the installed set. Passing nil clears it,
// which is how a test stops leaking into the next one.
func SetDispatchMiddlewares(mws []DispatchMiddleware) {
	dispatchMu.Lock()
	defer dispatchMu.Unlock()
	dispatchMiddlewares = mws
}

// GetDispatchMiddlewares returns a copy of the installed set.
func GetDispatchMiddlewares() []DispatchMiddleware {
	dispatchMu.RLock()
	defer dispatchMu.RUnlock()
	mws := make([]DispatchMiddleware, len(dispatchMiddlewares))
	copy(mws, dispatchMiddlewares)
	return mws
}
