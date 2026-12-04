// Package modules is the registry of features a tenant can have, and the
// rules about which of them may be switched off.
//
// # Three senses of one word, named once so the import line is readable
//
// "Module" means three things in this repository, and they are nested:
// a Go module is a unit of compilation and release; a Lemmego module is a
// published package in this ecosystem; and a Module HERE is a FEATURE a
// tenant has or has not — scheduling, patrols, payroll. This package is the
// registry of the third kind, shipped as the second, which makes it the
// first. That is a naming cost accepted deliberately, because "feature" is
// already the word applications use for a flag that is on for ten percent of
// traffic, and this is not that.
//
// # What a module is, and is not
//
// A module is the unit of a tick in a settings screen, of a line on an
// invoice, and of a Go module an on-premise build can leave out of the
// binary entirely.
//
// It is not a layer and not a package. Authentication, tenancy and roles are
// the chassis: always compiled, present in every deployment, chosen by
// nobody. They appear here only as entries marked Core, so the permissions
// and navigation they declare have a module to belong to.
//
// # Standard library only
//
// The decisions here — is this name usable, do this module's dependencies
// resolve, is the graph acyclic, is this one enabled — are exactly the kind
// whose bugs are invisible in an integration test and obvious in a table. So
// they are separated from everything that needs a database or a request:
// modules/store reads a tenant's enablement, modules/host carries the
// framework seam, and this package can be exercised without either.
package modules

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// NamePattern is the shape of a module name.
//
// Exported because the migration that creates the enablement table uses this
// exact string in its CHECK constraint, for the reason rbac.CodePattern is
// exported: two copies of a rule disagree eventually, and the way they
// disagree is a value Go accepts and the database refuses.
//
// The same shape as the first segment of a permission code, deliberately —
// site.create belongs to the site module, and a registry entry whose name
// could not be a code's prefix would be a module whose permissions cannot be
// attributed to it.
const NamePattern = `^[a-z][a-z0-9_]*$`

var nameShape = regexp.MustCompile(NamePattern)

var (
	// ErrBadName means a module name is not usable.
	ErrBadName = errors.New("modules: unusable module name")

	// ErrDuplicate means a module was registered twice.
	ErrDuplicate = errors.New("modules: module registered twice")

	// ErrUnknown means a name is not registered by this build.
	ErrUnknown = errors.New("modules: no such module")

	// ErrMissingDependency means a module requires something that is not
	// registered, or not enabled.
	ErrMissingDependency = errors.New("modules: a required module is missing")

	// ErrCycle means the dependency graph is not a graph anybody can boot.
	ErrCycle = errors.New("modules: the dependency graph has a cycle")

	// ErrCore means the operation is refused because the module is part of
	// the chassis.
	ErrCore = errors.New("modules: a core module cannot be switched off")

	// ErrRequiredByAnother means something enabled depends on it.
	ErrRequiredByAnother = errors.New("modules: another enabled module requires it")
)

// Module is one feature.
type Module struct {
	// Name is the key: lowercase, no dots, and the prefix of every
	// permission code the module declares.
	Name string

	// Title and Description are what a person switching it on reads.
	Title       string
	Description string

	// Core marks the chassis. A core module is always enabled, cannot be
	// switched off, and is not offered in a picker.
	Core bool

	// Requires names modules that must be enabled for this one to work.
	//
	// It exists because a module's tables may hold a real foreign key into
	// another module's — rounds into forms, for instance — and a foreign key
	// cannot reference a table that is absent from the build. So the
	// dependency is declared here, the graph is checked for cycles at boot,
	// and a tenant cannot enable rounds with forms off.
	Requires []string

	// Terms are the module's default vocabulary. A tenant may override these
	// values without changing the schema or the module's code.
	Terms []Term

	// Navigation contains the links this module contributes. NavigationFor
	// filters them by enablement and by what the reader is allowed to do.
	Navigation []NavigationItem

	// Weight orders this module's navigation against other modules'. Lower
	// comes first; equal weights fall back to the module name.
	//
	// It exists because the alternative default is worse than it looks:
	// ordering a menu by module name is deterministic, which is what a test
	// wants, and arbitrary, which is not what a reader wants — "Attendance,
	// Payroll, Scheduling" puts the thing people open every morning third
	// because of a letter. Zero everywhere keeps the alphabetical order, so
	// a registry that does not care need not say so.
	Weight int
}

// NavigationItem is one link a module contributes.
type NavigationItem struct {
	// Label is what the reader sees; Href is where it goes.
	Label string
	Href  string
	// Section is an optional host-visible grouping label. The host decides how
	// to order and render sections; the plugin only declares the destination
	// for its links.
	Section string
	// Icon is a UI-neutral icon key the consuming application can map to its
	// icon library. It is optional so existing plugins remain compatible.
	Icon string

	// Permission names the ability a reader needs for this link to appear.
	// Blank means the link is shown to anybody who can see the module at
	// all — which is a decision to make deliberately rather than by
	// omission, because a link nobody may follow is a 403 wearing a menu
	// entry.
	Permission string

	// Module is filled in by NavigationFor, so a caller rendering a flat
	// list can still tell which feature a link belongs to. A value set by
	// hand here is overwritten.
	Module string
}

// Term is one piece of vocabulary supplied by a module.
//
// Vocabulary is deliberately NOT translation. A term is what this tenant
// calls a thing — one customer's "guard" is another's "officer" and a
// third's "technician" — and every one of those is the same English word
// set. Translation is lemmego/i18n, whose catalogue is process-wide; a
// per-tenant catalogue per locale is a different and much larger thing, and
// conflating them would make both worse.
type Term struct {
	Key      string `json:"key"`
	Singular string `json:"singular"`
	Plural   string `json:"plural"`
}

// KeyPattern is the shape of a term key, exported for a CHECK constraint for
// the reason NamePattern is.
const KeyPattern = `^[a-z][a-z0-9_]*$`

var keyShape = regexp.MustCompile(KeyPattern)

// Validate reports whether a term is usable.
func (t Term) Validate() error {
	if !keyShape.MatchString(t.Key) {
		return fmt.Errorf("modules: unusable term key %q — lowercase letters, "+
			"digits and underscores, starting with a letter", t.Key)
	}
	if strings.TrimSpace(t.Singular) == "" || strings.TrimSpace(t.Plural) == "" {
		return fmt.Errorf("modules: term %q needs both a singular and a plural; "+
			"a blank one renders as nothing and reads as a missing field", t.Key)
	}
	return nil
}

// Validate reports whether this declaration is usable on its own.
func (m Module) Validate() error {
	if !nameShape.MatchString(m.Name) {
		return fmt.Errorf("%w: %q — lowercase letters, digits and underscores, "+
			"starting with a letter", ErrBadName, m.Name)
	}
	if strings.TrimSpace(m.Title) == "" {
		return fmt.Errorf("%w: %q has no title", ErrBadName, m.Name)
	}
	if strings.TrimSpace(m.Description) == "" {
		return fmt.Errorf("%w: %q has no description, and a picker with blank rows "+
			"is a screen nobody can use", ErrBadName, m.Name)
	}
	for _, required := range m.Requires {
		if required == m.Name {
			return fmt.Errorf("%w: %q requires itself", ErrCycle, m.Name)
		}
	}
	if m.Core && len(m.Requires) > 0 {
		// Not a restriction for its own sake. A core module is always
		// enabled, so a dependency it declares is either also core — in
		// which case the declaration says nothing — or optional, in which
		// case the chassis depends on a feature somebody can switch off.
		return fmt.Errorf("%w: the core module %q declares dependencies, which would "+
			"make the chassis depend on something switchable", ErrBadName, m.Name)
	}
	for _, term := range m.Terms {
		if err := term.Validate(); err != nil {
			return fmt.Errorf("%s: %w", m.Name, err)
		}
	}
	for _, item := range m.Navigation {
		if strings.TrimSpace(item.Label) == "" || strings.TrimSpace(item.Href) == "" {
			return fmt.Errorf("%w: %q contributes a navigation item with no label "+
				"or no href", ErrBadName, m.Name)
		}
	}
	return nil
}

// Registry is every module this build has.
//
// A value the application builds, not a package-level registry filled by
// init: a global works until a test wants two of them, and then one test's
// registrations satisfy another's assertions.
type Registry struct {
	byName map[string]Module
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{byName: map[string]Module{}} }

// Add registers modules, refusing anything unusable.
func (r *Registry) Add(modules ...Module) error {
	for _, module := range modules {
		if err := module.Validate(); err != nil {
			return err
		}
		if _, exists := r.byName[module.Name]; exists {
			return fmt.Errorf("%w: %q", ErrDuplicate, module.Name)
		}
		r.byName[module.Name] = module
	}
	return nil
}

// Validate checks the registry as a whole: every dependency is registered,
// and the graph is acyclic.
//
// Called at boot. A cycle is not a thing to discover when a tenant tries to
// enable something — it is a declaration error, and the only honest moment
// to report it is before the application serves anything.
func (r *Registry) Validate() error {
	for _, module := range r.All() {
		for _, required := range module.Requires {
			if _, registered := r.byName[required]; !registered {
				return fmt.Errorf("%w: %q requires %q, which no module registers",
					ErrMissingDependency, module.Name, required)
			}
		}
	}

	// Depth-first, with a path so the error can name the cycle. "There is a
	// cycle" sends somebody reading twenty declarations; "a -> b -> a" does
	// not.
	state := map[string]int{} // 0 unvisited, 1 on the stack, 2 done
	var path []string
	var walk func(name string) error
	walk = func(name string) error {
		switch state[name] {
		case 1:
			return fmt.Errorf("%w: %s → %s", ErrCycle, strings.Join(path, " → "), name)
		case 2:
			return nil
		}
		state[name] = 1
		path = append(path, name)
		for _, required := range r.byName[name].Requires {
			if err := walk(required); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		state[name] = 2
		return nil
	}
	for _, module := range r.All() {
		if err := walk(module.Name); err != nil {
			return err
		}
	}
	return nil
}

// Get returns one module.
func (r *Registry) Get(name string) (Module, bool) {
	module, registered := r.byName[name]
	return module, registered
}

// All returns every module, sorted by name.
func (r *Registry) All() []Module {
	all := make([]Module, 0, len(r.byName))
	for _, module := range r.byName {
		all = append(all, module)
	}
	slices.SortFunc(all, func(a, b Module) int { return strings.Compare(a.Name, b.Name) })
	return all
}

// CoreNames and OptionalNames split the registry, sorted.
func (r *Registry) CoreNames() []string     { return r.names(true) }
func (r *Registry) OptionalNames() []string { return r.names(false) }

func (r *Registry) names(core bool) []string {
	var names []string
	for _, module := range r.All() {
		if module.Core == core {
			names = append(names, module.Name)
		}
	}
	return names
}

// Len is how many modules this build has.
func (r *Registry) Len() int { return len(r.byName) }

// DependentsOf names the registered modules that require this one, sorted.
func (r *Registry) DependentsOf(name string) []string {
	var dependents []string
	for _, module := range r.All() {
		if slices.Contains(module.Requires, name) {
			dependents = append(dependents, module.Name)
		}
	}
	return dependents
}

// CanEnable reports whether a tenant may switch a module on, given what it
// already has.
//
// Transitive by construction: the dependency's own dependencies were
// required when IT was enabled, and nothing can be enabled before them. So
// one level of checking is enough, and a test says so.
func (r *Registry) CanEnable(enabled Set, name string) error {
	module, registered := r.Get(name)
	if !registered {
		return fmt.Errorf("%w: %q", ErrUnknown, name)
	}
	var missing []string
	for _, required := range module.Requires {
		if !enabled.Enabled(required) {
			missing = append(missing, required)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %q needs %s", ErrMissingDependency, name, strings.Join(missing, ", "))
	}
	return nil
}

// CanDisable reports whether a tenant may switch a module off.
func (r *Registry) CanDisable(enabled Set, name string) error {
	module, registered := r.Get(name)
	if !registered {
		return fmt.Errorf("%w: %q", ErrUnknown, name)
	}
	if module.Core {
		return fmt.Errorf("%w: %q", ErrCore, name)
	}
	var blocking []string
	for _, dependent := range r.DependentsOf(name) {
		if enabled.Enabled(dependent) {
			blocking = append(blocking, dependent)
		}
	}
	if len(blocking) > 0 {
		// Refused rather than cascaded. Switching off forms and silently
		// switching off rounds with it would be a tick that removed two
		// features, one of which nobody mentioned — and rounds holds patrol
		// history, which is not a thing to make disappear as a side effect.
		return fmt.Errorf("%w: %q is required by %s", ErrRequiredByAnother, name,
			strings.Join(blocking, ", "))
	}
	return nil
}

// Select returns the subset of this registry named by names, plus every core
// module and every dependency the named modules transitively require.
//
// This is the on-premise build's question asked of a registry rather than of
// a linker: "if this deployment bought scheduling and attendance, what does
// it have?" Depending on something that is not registered is an error here
// rather than a silent omission, because a build that quietly dropped a
// dependency would fail at the first foreign key instead of at boot.
func (r *Registry) Select(names ...string) (*Registry, error) {
	selected := NewRegistry()
	var take func(name string) error
	take = func(name string) error {
		if _, already := selected.Get(name); already {
			return nil
		}
		module, registered := r.Get(name)
		if !registered {
			return fmt.Errorf("%w: %q", ErrUnknown, name)
		}
		// Added before recursing, so a cycle terminates here rather than
		// overflowing the stack. Validate reports the cycle properly.
		if err := selected.Add(module); err != nil {
			return err
		}
		for _, required := range module.Requires {
			if err := take(required); err != nil {
				return fmt.Errorf("%q requires %w", name, err)
			}
		}
		return nil
	}
	for _, name := range append(r.CoreNames(), names...) {
		if err := take(name); err != nil {
			return nil, err
		}
	}
	return selected, selected.Validate()
}

// NavigationFor returns the links a reader should see, in registry order,
// each stamped with the module it came from.
//
// allows answers whether the reader has an ability. A nil allows means every
// permission-gated link is shown, which is the right default for a build
// with no authorization at all and the wrong one for everything else — so it
// is spelled out rather than left to be discovered.
//
// The order is by Module.Weight, then by module name, then as each module
// declared its own links — so a module's links stay together and a reader's
// menu does not reorder itself when an unrelated module is added.
//
// Pure, and that is the point: the filtering rule is three conditions that
// interact, and a test over a table says what it does without booting an
// application or signing anybody in.
func (r *Registry) NavigationFor(enabled Set, allows func(permission string) bool) []NavigationItem {
	ordered := r.All()
	slices.SortStableFunc(ordered, func(a, b Module) int {
		if a.Weight != b.Weight {
			return a.Weight - b.Weight
		}
		return strings.Compare(a.Name, b.Name)
	})

	var items []NavigationItem
	for _, module := range ordered {
		// Core is always on, whatever the set says — the same rule Union
		// applies, and for the same reason: a cache entry must not be able
		// to hide the chassis.
		if !module.Core && !enabled.Enabled(module.Name) {
			continue
		}
		for _, item := range module.Navigation {
			if item.Permission != "" && allows != nil && !allows(item.Permission) {
				continue
			}
			item.Module = module.Name
			items = append(items, item)
		}
	}
	return items
}

// DefaultTerms is every term the registry's modules declare, sorted by key.
//
// Two modules declaring the same key is not an error: the later one by name
// wins, deterministically, and a registry whose modules disagree about what
// to call something has a naming problem rather than a loading problem.
func (r *Registry) DefaultTerms() []Term {
	var terms []Term
	for _, module := range r.All() {
		terms = append(terms, module.Terms...)
	}
	return MergeTerms(terms, nil)
}

// MergeTerms layers overrides over defaults, sorted by key.
func MergeTerms(defaults, overrides []Term) []Term {
	merged := make(map[string]Term, len(defaults)+len(overrides))
	for _, term := range defaults {
		merged[term.Key] = term
	}
	for _, term := range overrides {
		merged[term.Key] = term
	}
	terms := make([]Term, 0, len(merged))
	for _, term := range merged {
		terms = append(terms, term)
	}
	slices.SortFunc(terms, func(a, b Term) int { return strings.Compare(a.Key, b.Key) })
	return terms
}

// TermsByKey is the lookup shape a page wants.
//
// The snapshot is a sorted slice so a merge is deterministic and a cache
// entry is stable; a template needs direct lookup, so that a renamed term
// cannot silently fall back to its default.
func TermsByKey(terms []Term) map[string]Term {
	keyed := make(map[string]Term, len(terms))
	for _, term := range terms {
		keyed[term.Key] = term
	}
	return keyed
}

// Set is the modules one tenant has.
//
// Immutable, and the zero value enables NOTHING. That is the direction this
// has to fail: an empty set that meant "everything" would turn a cache miss
// answered badly, or a middleware that did not run, into a tenant with every
// feature it never bought.
type Set struct {
	names map[string]struct{}
}

// NewSet returns a set holding exactly these names.
func NewSet(names ...string) Set {
	held := make(map[string]struct{}, len(names))
	for _, name := range names {
		held[name] = struct{}{}
	}
	return Set{names: held}
}

// Enabled reports whether a module is on.
func (s Set) Enabled(name string) bool {
	_, on := s.names[name]
	return on
}

// Names returns the enabled modules, sorted.
func (s Set) Names() []string {
	names := make([]string, 0, len(s.names))
	for name := range s.names {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Len is how many modules are enabled.
func (s Set) Len() int { return len(s.names) }

// Union adds a registry's core modules to a list of names the database gave.
//
// The one place "core is always on" is decided, so that a store answers what
// its table holds rather than what the rule says — which is what makes the
// two separable in a test. It also means a cache entry cannot switch the
// chassis off, because the union happens after the entry is read, every
// time.
func Union(registry *Registry, enabled []string) Set {
	if registry == nil {
		return NewSet(enabled...)
	}
	return NewSet(append(registry.CoreNames(), enabled...)...)
}

// Snapshot is the wire form, for a cache.
type Snapshot struct {
	Names []string `json:"names"`
}

// Snapshot converts a set for storage.
func (s Set) Snapshot() Snapshot { return Snapshot{Names: s.Names()} }

// FromSnapshot converts a stored set back.
func FromSnapshot(snapshot Snapshot) Set { return NewSet(snapshot.Names...) }

// TermsSnapshot is the wire form of a tenant's resolved vocabulary.
type TermsSnapshot struct {
	Terms []Term `json:"terms"`
}

// CacheKey is where one tenant's enabled set is cached, and TermsCacheKey
// where its vocabulary is.
//
// Both are versioned, so an entry written by an older build is a miss rather
// than a misreading.
//
// Neither is length-prefixed, and the contrast with rbac.CacheKey is worth
// stating so that nobody "fixes" one of them to match the other. That key
// joins TWO opaque strings — a scope and a subject, either of which may
// contain a colon — so a separator alone collides and it has to encode the
// boundary. These join one opaque string to a trailing literal, so the key
// is already injective in the scope: only the kind can follow the final
// colon, and the two kinds differ. The rule is that the number of free
// fields decides, not the look of the key.
func CacheKey(scope string) string      { return "modules:v1:" + scope + ":modules" }
func TermsCacheKey(scope string) string { return "modules:v1:" + scope + ":terms" }

// CacheTag is the tag a flush uses to invalidate everything cached for one
// tenant. An application may deliberately pass rbac's tag instead: a role
// change and a module change both want one flush, and sharing a tag is what
// makes that one call rather than two that can get out of step.
func CacheTag(scope string) string { return "modules:" + scope }
