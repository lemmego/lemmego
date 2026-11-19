package modules_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/lemmego/modules"
)

func mod(name string, requires ...string) modules.Module {
	return modules.Module{
		Name:        name,
		Title:       strings.ToUpper(name[:1]) + name[1:],
		Description: "The " + name + " module",
		Requires:    requires,
	}
}

func core(name string) modules.Module {
	m := mod(name)
	m.Core = true
	return m
}

func registry(t *testing.T, all ...modules.Module) *modules.Registry {
	t.Helper()
	r := modules.NewRegistry()
	if err := r.Add(all...); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAWellFormedModuleIsAccepted(t *testing.T) {
	for _, module := range []modules.Module{
		mod("scheduling"),
		mod("rounds", "forms"),
		core("tenancy"),
		{Name: "a", Title: "A", Description: "x"},
		{Name: "pay_periods", Title: "Pay periods", Description: "x",
			Terms:      []modules.Term{{Key: "worker", Singular: "Guard", Plural: "Guards"}},
			Navigation: []modules.NavigationItem{{Label: "Shifts", Href: "/shifts"}}},
	} {
		if err := module.Validate(); err != nil {
			t.Errorf("%q: %v", module.Name, err)
		}
	}
}

func TestAMalformedModuleIsRefused(t *testing.T) {
	for name, module := range map[string]modules.Module{
		"empty name":       {Name: "", Title: "X", Description: "x"},
		"uppercase":        {Name: "Scheduling", Title: "X", Description: "x"},
		"dotted":           {Name: "a.b", Title: "X", Description: "x"},
		"hyphen":           {Name: "pay-periods", Title: "X", Description: "x"},
		"digit first":      {Name: "1a", Title: "X", Description: "x"},
		"no title":         {Name: "a", Title: "", Description: "x"},
		"blank title":      {Name: "a", Title: "   ", Description: "x"},
		"no description":   {Name: "a", Title: "A", Description: ""},
		"bad term key":     {Name: "a", Title: "A", Description: "x", Terms: []modules.Term{{Key: "Worker", Singular: "s", Plural: "p"}}},
		"term no plural":   {Name: "a", Title: "A", Description: "x", Terms: []modules.Term{{Key: "worker", Singular: "s", Plural: " "}}},
		"nav without href": {Name: "a", Title: "A", Description: "x", Navigation: []modules.NavigationItem{{Label: "Shifts"}}},
		"nav without label": {Name: "a", Title: "A", Description: "x",
			Navigation: []modules.NavigationItem{{Href: "/shifts"}}},
	} {
		if err := module.Validate(); err == nil {
			t.Errorf("%s (%q) was accepted", name, module.Name)
		}
	}
}

// A core module that declares a dependency is a chassis that depends on
// something switchable, which is a contradiction rather than a configuration choice.
func TestACoreModuleCannotDependOnAnything(t *testing.T) {
	module := mod("tenancy", "scheduling")
	module.Core = true
	if err := module.Validate(); !errors.Is(err, modules.ErrBadName) {
		t.Fatalf("a core module with dependencies was accepted: %v", err)
	}
}

func TestSelfDependenceIsACycle(t *testing.T) {
	if err := mod("a", "a").Validate(); !errors.Is(err, modules.ErrCycle) {
		t.Fatal("a module requiring itself was accepted")
	}
}

func TestARegistryRefusesADuplicate(t *testing.T) {
	r := modules.NewRegistry()
	if err := r.Add(mod("scheduling")); err != nil {
		t.Fatal(err)
	}
	if err := r.Add(mod("scheduling")); !errors.Is(err, modules.ErrDuplicate) {
		t.Fatalf("a duplicate was accepted: %v", err)
	}
	if r.Len() != 1 {
		t.Errorf("registry holds %d, want 1", r.Len())
	}
}

func TestAnUnregisteredDependencyIsABootError(t *testing.T) {
	r := registry(t, mod("rounds", "forms"))
	err := r.Validate()
	if !errors.Is(err, modules.ErrMissingDependency) {
		t.Fatalf("validate = %v, want ErrMissingDependency", err)
	}
	// The error must name both ends, or it sends somebody reading every
	// declaration to find which one is wrong.
	if !strings.Contains(err.Error(), "rounds") || !strings.Contains(err.Error(), "forms") {
		t.Errorf("error does not name both modules: %v", err)
	}
}

// The error has to name the cycle rather than announce one. "There is a
// cycle" sends somebody reading twenty declarations; "a → b → a" does not.
func TestACycleIsReportedWithItsPath(t *testing.T) {
	r := registry(t, mod("a", "b"), mod("b", "c"), mod("c", "a"))
	err := r.Validate()
	if !errors.Is(err, modules.ErrCycle) {
		t.Fatalf("validate = %v, want ErrCycle", err)
	}
	for _, name := range []string{"a", "b", "c"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("cycle error does not name %q: %v", name, err)
		}
	}
	if !strings.Contains(err.Error(), "→") {
		t.Errorf("cycle error shows no path: %v", err)
	}
}

// A diamond is not a cycle, and a depth-first walk that marked nodes "seen"
// rather than "on the stack" would call it one.
func TestADiamondIsNotACycle(t *testing.T) {
	r := registry(t, mod("top", "left", "right"), mod("left", "base"), mod("right", "base"), mod("base"))
	if err := r.Validate(); err != nil {
		t.Fatalf("a diamond was reported as a cycle: %v", err)
	}
}

func TestCanEnableNeedsTheDependenciesOn(t *testing.T) {
	r := registry(t, mod("forms"), mod("rounds", "forms"))

	if err := r.CanEnable(modules.NewSet(), "rounds"); !errors.Is(err, modules.ErrMissingDependency) {
		t.Errorf("rounds was enabled with forms off: %v", err)
	}
	if err := r.CanEnable(modules.NewSet("forms"), "rounds"); err != nil {
		t.Errorf("rounds was refused with forms on: %v", err)
	}
	if err := r.CanEnable(modules.NewSet(), "nope"); !errors.Is(err, modules.ErrUnknown) {
		t.Errorf("an unregistered module was enabled: %v", err)
	}
}

// One level of checking is enough because nothing can be enabled before its
// own dependencies — so by the time b is on, a is too. This asserts that
// claim rather than trusting it.
func TestEnablementIsTransitiveByConstruction(t *testing.T) {
	r := registry(t, mod("a"), mod("b", "a"), mod("c", "b"))

	// c cannot go on with only b, because b could not have gone on without a.
	if err := r.CanEnable(modules.NewSet("b"), "c"); err != nil {
		t.Fatalf("c was refused with b on: %v", err)
	}
	// And the state that would make that wrong is itself unreachable:
	if err := r.CanEnable(modules.NewSet(), "b"); err == nil {
		t.Fatal("b was enabled with a off, so a set holding b but not a is reachable " +
			"and one level of checking is NOT enough")
	}
}

func TestCanDisableRefusesCoreAndDependedOn(t *testing.T) {
	r := registry(t, core("tenancy"), mod("forms"), mod("rounds", "forms"))

	if err := r.CanDisable(modules.NewSet("tenancy"), "tenancy"); !errors.Is(err, modules.ErrCore) {
		t.Errorf("a core module was switched off: %v", err)
	}
	if err := r.CanDisable(modules.NewSet("forms", "rounds"), "forms"); !errors.Is(err, modules.ErrRequiredByAnother) {
		t.Errorf("forms was switched off with rounds on: %v", err)
	}
	// Refused, not cascaded: switching off forms must not take rounds with
	// it, because rounds holds history nobody asked to delete.
	if err := r.CanDisable(modules.NewSet("forms"), "forms"); err != nil {
		t.Errorf("forms was refused with rounds off: %v", err)
	}
}

// The on-premise question, asked of the registry rather than of the linker.
func TestSelectTakesDependenciesAndCore(t *testing.T) {
	r := registry(t, core("tenancy"), mod("forms"), mod("rounds", "forms"),
		mod("scheduling"), mod("payroll", "scheduling"))

	selected, err := r.Select("rounds")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"forms", "rounds", "tenancy"}
	if got := names(selected); !slices.Equal(got, want) {
		t.Errorf("Select(rounds) = %v, want %v", got, want)
	}

	if _, err := r.Select("nope"); !errors.Is(err, modules.ErrUnknown) {
		t.Errorf("selecting an unregistered module succeeded: %v", err)
	}

	// And the selection is itself a valid registry, which is the property
	// that makes it usable: a build that dropped a dependency would fail at
	// its first foreign key rather than at boot.
	if err := selected.Validate(); err != nil {
		t.Errorf("the selection does not validate: %v", err)
	}
}

func names(r *modules.Registry) []string {
	var out []string
	for _, m := range r.All() {
		out = append(out, m.Name)
	}
	return out
}

// The direction a set has to fail.
func TestTheZeroSetEnablesNothing(t *testing.T) {
	var set modules.Set
	for _, name := range []string{"scheduling", "rounds", "", "anything"} {
		if set.Enabled(name) {
			t.Errorf("the zero set enables %q", name)
		}
	}
	if set.Len() != 0 {
		t.Errorf("Len = %d, want 0", set.Len())
	}
	if modules.NewSet().Enabled("scheduling") {
		t.Error("an empty set enables a module")
	}
}

// The union is the one place "core is always on" is decided, and it happens
// after a cache read every time — so no stored entry can switch the chassis
// off.
func TestUnionAddsCoreAndNotOptional(t *testing.T) {
	r := registry(t, core("tenancy"), core("identity"), mod("scheduling"), mod("payroll"))

	set := modules.Union(r, []string{"scheduling"})
	for _, on := range []string{"tenancy", "identity", "scheduling"} {
		if !set.Enabled(on) {
			t.Errorf("%q is off after the union", on)
		}
	}
	if set.Enabled("payroll") {
		t.Error("payroll is on, and nothing enabled it")
	}

	// A hostile or stale snapshot that names no core module still cannot
	// switch one off.
	if !modules.Union(r, nil).Enabled("tenancy") {
		t.Error("an empty snapshot switched the chassis off")
	}
}

func TestASnapshotRoundTrips(t *testing.T) {
	for _, set := range []modules.Set{
		modules.NewSet(),
		modules.NewSet("scheduling"),
		modules.NewSet("scheduling", "rounds", "forms"),
	} {
		raw, err := json.Marshal(set.Snapshot())
		if err != nil {
			t.Fatal(err)
		}
		var snapshot modules.Snapshot
		if err := json.Unmarshal(raw, &snapshot); err != nil {
			t.Fatal(err)
		}
		restored := modules.FromSnapshot(snapshot)
		if !slices.Equal(restored.Names(), set.Names()) {
			t.Errorf("%s restored as %v, want %v", raw, restored.Names(), set.Names())
		}
	}

	// A shape an older build might have left: nothing enabled, never
	// everything.
	var snapshot modules.Snapshot
	if err := json.Unmarshal([]byte(`{}`), &snapshot); err != nil {
		t.Fatal(err)
	}
	if modules.FromSnapshot(snapshot).Len() != 0 {
		t.Error("an empty snapshot restored as a non-empty set")
	}
}

func TestTheCacheKeysAreDistinctAndVersioned(t *testing.T) {
	modulesKey, termsKey := modules.CacheKey("ws-1"), modules.TermsCacheKey("ws-1")
	if modulesKey == termsKey {
		t.Fatalf("the two kinds share a key: %q", modulesKey)
	}
	if modules.CacheKey("ws-1") == modules.CacheKey("ws-2") {
		t.Fatal("two scopes share a key")
	}
	for _, key := range []string{modulesKey, termsKey} {
		if !strings.Contains(key, ":v1:") {
			t.Errorf("%q carries no version, so an old entry would be read as a new one", key)
		}
	}
	if modules.CacheTag("ws-1") == modules.CacheTag("ws-2") {
		t.Error("two scopes share a cache tag, so one flush would empty both")
	}
}

// The claim the cache-key comment makes: with the kind as a trailing
// literal, the key is injective in the scope — so no pair of scopes, however
// they are spelled, can produce one key. The colon-containing scopes are the
// ones that would collide if the kind were in the middle.
func TestNoTwoScopesShareACacheKey(t *testing.T) {
	scopes := []string{"", "a", "acme", "acme:eu", "acme:modules", "acme:terms",
		"modules", "terms", "1:a", "a:1"}
	seen := map[string]string{}
	for _, scope := range scopes {
		for _, key := range []string{modules.CacheKey(scope), modules.TermsCacheKey(scope)} {
			if other, clash := seen[key]; clash {
				t.Errorf("scope %q and scope %q share the key %q", scope, other, key)
				continue
			}
			seen[key] = scope
		}
	}
}
