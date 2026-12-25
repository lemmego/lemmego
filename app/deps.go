package app

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
)

// Key names a service by the type it is registered under — the T of
// Register[T] and Get[T] — so one provider can say it registers one and
// another that it needs one:
//
//	func (*Provider) Provides() []app.Key { return []app.Key{app.KeyOf[pay.Store]()} }
//	func (*Provider) Needs() []app.Key    { return []app.Key{app.KeyOf[db.Connection]()} }
//
// Keys are compared by type alone. Make them once, in Needs and Provides,
// which the configure phase calls once per application; nothing reads them
// while serving.
type Key struct {
	t        reflect.Type
	optional bool
}

// KeyOf is the Key of the service registered under exactly T.
func KeyOf[T any]() Key { return Key{t: reflect.TypeFor[T]()} }

// Optional marks a need the provider can do without: it is started after
// any provider that provides the key, as a required need is, but a key
// nothing provides is not an error. The session provider needs the
// database connection this way, because only SESSION_DRIVER=database uses
// it. In Provides it means nothing.
func (k Key) Optional() Key {
	k.optional = true
	return k
}

// IsOptional reports whether the key was marked Optional.
func (k Key) IsOptional() bool { return k.optional }

// Type is the type the service is registered under.
func (k Key) Type() reflect.Type { return k.t }

// String names the type, as "db.Connection" or "*orm.DB".
func (k Key) String() string {
	if k.t == nil {
		return "<nil>"
	}
	return k.t.String()
}

// Needer is a provider that needs services other providers register. The
// configure phase starts every provider that provides one of them first,
// whatever order the providers are listed in, and a required need nothing
// registered stops the boot before the provider's Provide runs, saying what
// is missing.
//
// It is optional: a provider without it starts where it is listed, as every
// provider did before v0.8.0.
type Needer interface {
	Needs() []Key
}

// Supplier is a provider that registers services other providers may need.
// Declaring them is what lets a Needer be listed before it.
type Supplier interface {
	Provides() []Key
}

// providedBy holds what ProvidedBy recorded: for a missing need, what would
// provide it. It is written from package init functions and read only to
// word an error.
var providedBy sync.Map // reflect.Type → string

// ProvidedBy records what provides a T, for the error a provider needing
// one gets when nothing does. A package defining a service type others need
// calls it from init, once:
//
//	func init() {
//	    app.ProvidedBy[db.Connection]("a database connector, such as &ormconnector.Provider{} (lemmego.org/connectors/orm)")
//	}
func ProvidedBy[T any](what string) {
	providedBy.Store(reflect.TypeFor[T](), what)
}

func providedByHint(t reflect.Type) string {
	if v, ok := providedBy.Load(t); ok {
		return v.(string)
	}
	return ""
}

// providerSlot is one provider in the order the application starts them:
// where it was listed, what it needs, and whether something listed provides
// each need.
type providerSlot struct {
	provider Provider
	listed   int // 1-based position in the list, after app.Lazy and app.When
	needs    []Key
	provides []Key
}

func (s providerSlot) label() string {
	return fmt.Sprintf("provider %d (%T)", s.listed, s.provider)
}

// dependenciesOf reads what p declares: from p itself, or else from the
// first provider down its Unwrap chain that declares them, as the configure
// phase reads LoadConfig. A struct that embeds a module's provider declares
// what the module's provider declares, because the methods are promoted.
func dependenciesOf(p Provider) (needs, provides []Key) {
	var needer Needer
	var supplier Supplier
	for depth := 0; p != nil && depth <= 16 && (needer == nil || supplier == nil); depth++ {
		if needer == nil {
			needer, _ = p.(Needer)
		}
		if supplier == nil {
			supplier, _ = p.(Supplier)
		}
		wrapper, ok := p.(Wrapper)
		if !ok {
			break
		}
		p = wrapper.Unwrap()
		if isNilService(p) {
			break
		}
	}
	if needer != nil {
		needs = needer.Needs()
	}
	if supplier != nil {
		provides = supplier.Provides()
	}
	return needs, provides
}

// orderProviders sorts providers so that each starts after every provider
// that provides something it needs.
//
// The list is walked in order, and a provider whose need is provided by one
// listed later pulls that provider — and, first, whatever it needs — forward
// to start just before it. Nothing else moves: a list that already
// satisfies every declared need is returned unchanged, and providers that
// declare nothing keep their order relative to each other, so the session
// provider listed above inertia still starts above it when the connector
// both need is listed below them.
//
// A cycle is an error naming every provider in it and what each needs from
// the next. A need nothing listed provides is not an error here: a provider
// that registers the service without declaring it may be listed earlier,
// so it is checked when the needing provider is about to start.
func orderProviders(providers []Provider) ([]providerSlot, error) {
	n := len(providers)
	slots := make([]providerSlot, n)
	declared := false
	for i, p := range providers {
		needs, provides := dependenciesOf(p)
		slots[i] = providerSlot{provider: p, listed: i + 1, needs: needs, provides: provides}
		declared = declared || len(needs) > 0
	}
	if !declared {
		return slots, nil
	}

	suppliers := make(map[reflect.Type][]int, n)
	for i, s := range slots {
		for _, k := range s.provides {
			if k.t != nil {
				suppliers[k.t] = append(suppliers[k.t], i)
			}
		}
	}
	// waitsOn[i] is the providers i needs something from, in list order,
	// each with the first key it needs from it.
	waitsOn := make([][]dep, n)
	for i, s := range slots {
		seen := map[int]bool{}
		for _, k := range s.needs {
			for _, j := range suppliers[k.t] {
				if j != i && !seen[j] {
					seen[j] = true
					waitsOn[i] = append(waitsOn[i], dep{on: j, key: k})
				}
			}
		}
		slices.SortFunc(waitsOn[i], func(a, b dep) int { return a.on - b.on })
	}

	const (
		unvisited = iota
		visiting
		placed
	)
	state := make([]int, n)
	ordered := make([]providerSlot, 0, n)
	var stack []dep // the path being visited: each provider and the key it was reached for
	var visit func(i int, key Key) error
	visit = func(i int, key Key) error {
		switch state[i] {
		case placed:
			return nil
		case visiting:
			// i is on the stack: from its first appearance on is a cycle.
			at := 0
			for k, d := range stack {
				if d.on == i {
					at = k
					break
				}
			}
			path := append(append([]dep(nil), stack[at:]...), dep{on: i, key: key})
			return cycleError(slots, path)
		}
		state[i] = visiting
		stack = append(stack, dep{on: i, key: key})
		for _, d := range waitsOn[i] {
			if err := visit(d.on, d.key); err != nil {
				return err
			}
		}
		stack = stack[:len(stack)-1]
		state[i] = placed
		ordered = append(ordered, slots[i])
		return nil
	}
	for i := range slots {
		if err := visit(i, Key{}); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}

// dep is a provider, by index, and the key it is needed for.
type dep struct {
	on  int
	key Key
}

// cycleError describes a cycle: path[0] needs path[1].key from path[1], and
// so on, the last element being path[0] again.
func cycleError(slots []providerSlot, path []dep) error {
	var b strings.Builder
	b.WriteString("the providers' declared needs form a cycle, so none of them can start first: ")
	for i := 0; i+1 < len(path); i++ {
		if i > 0 {
			b.WriteString("; ")
		}
		fmt.Fprintf(&b, "%s needs %s, which %s provides", slots[path[i].on].label(), path[i+1].key, slots[path[i+1].on].label())
	}
	b.WriteString(". Remove one of these needs, or mark it Optional if that provider can start without it")
	return &ProviderCycleError{msg: b.String()}
}

// ProviderCycleError is the configure-phase problem for providers whose
// declared needs form a cycle.
type ProviderCycleError struct{ msg string }

func (e *ProviderCycleError) Error() string { return e.msg }

// MissingNeedError is the boot error for a provider that needs a service
// nothing registered before it started.
type MissingNeedError struct {
	Provider string // "provider 3 (*queue.Provider)"
	Key      Key
	// Declared lists the providers that declared they provide Key, which
	// started first and did not register it.
	Declared []string
}

func (e *MissingNeedError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s needs %s, and nothing registered one before it started", e.Provider, e.Key)
	if len(e.Declared) > 0 {
		fmt.Fprintf(&b, ": %s declared it would and did not", strings.Join(e.Declared, " and "))
		return b.String()
	}
	b.WriteString(". No listed provider declares that it provides one")
	if hint := providedByHint(e.Key.t); hint != "" {
		fmt.Fprintf(&b, "; add %s to the providers", hint)
	} else {
		fmt.Fprintf(&b, "; add the provider that registers a %s to the providers", e.Key)
	}
	b.WriteString(" — the order they are listed in does not matter. A provider of your own that registers it should declare so with Provides() []app.Key")
	return b.String()
}

// checkNeeds reports the first required need of s that is not registered.
func (a *application) checkNeeds(s providerSlot, slots []providerSlot) error {
	for _, k := range s.needs {
		if k.optional || k.t == nil || a.serviceRegistry.has(k.t) {
			continue
		}
		var declared []string
		for _, other := range slots {
			if other.listed == s.listed {
				continue
			}
			for _, p := range other.provides {
				if p.t == k.t {
					declared = append(declared, other.label())
					break
				}
			}
		}
		return &MissingNeedError{Provider: s.label(), Key: k, Declared: declared}
	}
	return nil
}

func (r *ServiceRegistry) has(t reflect.Type) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.services[t]
	return ok
}
