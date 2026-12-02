package host_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/lemmego/api/app"

	"github.com/lemmego/modules"
	"github.com/lemmego/modules/host"
)

// A plugin that contributes nothing but its module and its wiring, which is
// the baseline every optional interface has to leave alone.
type plain struct{ module modules.Module }

func (p plain) Provide(*app.ProviderContext) error { return nil }
func (p plain) Module() modules.Module             { return p.module }

// Two contribution kinds, each declared by its own consumer — which is the
// whole mechanism. Neither type is known to the modules packages, and
// that is the point: an application using Casbin, or its own roles table,
// declares its own and this package never learns about either.
type permission struct {
	Code   string
	Module string
}

type grants interface{ Permissions() []permission }

type migration struct{ Name string }

type migrates interface{ Migrations() []migration }

// A plugin contributing both.
type full struct {
	plain
	codes []string
}

func (f full) Permissions() []permission {
	var out []permission
	for _, code := range f.codes {
		out = append(out, permission{Code: code, Module: f.module.Name})
	}
	return out
}

func (f full) Migrations() []migration {
	return []migration{{Name: "create_" + f.module.Name}}
}

// A plugin contributing permissions and no migrations, so the two kinds are
// collected independently rather than together.
type permsOnly struct {
	plain
	codes []string
}

func (p permsOnly) Permissions() []permission {
	var out []permission
	for _, code := range p.codes {
		out = append(out, permission{Code: code, Module: p.module.Name})
	}
	return out
}

func plugins() []host.Plugin {
	return []host.Plugin{
		full{plain{mod("scheduling")}, []string{"scheduling.view", "scheduling.create"}},
		permsOnly{plain{mod("payroll")}, []string{"payroll.view"}},
		plain{mod("settings")},
	}
}

// Each owning concern collects its own kind, and a plugin that contributes
// nothing is skipped rather than reported — because not contributing is the
// normal case.
func TestEachContributionKindIsCollectedIndependently(t *testing.T) {
	all := plugins()

	var codes []string
	for _, plugin := range host.Contributors[grants](all) {
		for _, p := range plugin.Permissions() {
			codes = append(codes, p.Code)
		}
	}
	want := []string{"scheduling.view", "scheduling.create", "payroll.view"}
	if !slices.Equal(codes, want) {
		t.Errorf("permissions = %v, want %v", codes, want)
	}

	var migrations []string
	for _, plugin := range host.Contributors[migrates](all) {
		for _, m := range plugin.Migrations() {
			migrations = append(migrations, m.Name)
		}
	}
	// Only one plugin migrates, so collecting migrations must not pick up
	// the two that merely grant.
	if migrated := []string{"create_scheduling"}; !slices.Equal(migrations, migrated) {
		t.Errorf("migrations = %v, want %v", migrations, migrated)
	}
}

// A kind nothing implements is empty rather than an error, which is what
// makes a new contribution kind additive: shipping the interface before any
// module implements it changes nothing.
func TestAnUnimplementedKindIsEmpty(t *testing.T) {
	type unrelated interface{ Terms() []modules.Term }
	if found := host.Contributors[unrelated](plugins()); len(found) != 0 {
		t.Errorf("found %d contributors of a kind nothing implements", len(found))
	}
}

// The order is the order given, so a composition root controls which
// module's permissions are registered first and a catalogue's duplicate
// error names the second one rather than an arbitrary one.
func TestContributorsPreserveTheOrderGiven(t *testing.T) {
	a := permsOnly{plain{mod("a")}, []string{"a.x"}}
	b := permsOnly{plain{mod("b")}, []string{"b.x"}}

	forward := host.Contributors[grants]([]host.Plugin{a, b})
	if forward[0].Permissions()[0].Code != "a.x" {
		t.Error("the order given was not preserved")
	}
	reverse := host.Contributors[grants]([]host.Plugin{b, a})
	if reverse[0].Permissions()[0].Code != "b.x" {
		t.Error("the order is not the order given")
	}
}

func TestRegistryOfBuildsAndValidates(t *testing.T) {
	registry, err := host.RegistryOf(plugins()...)
	if err != nil {
		t.Fatal(err)
	}
	if registry.Len() != 3 {
		t.Errorf("registry holds %d, want 3", registry.Len())
	}

	// A plugin whose module requires something no plugin registers is a boot
	// error and not a runtime surprise.
	broken := mod("rounds")
	broken.Requires = []string{"forms"}
	_, err = host.RegistryOf(append(plugins(), plain{broken})...)
	if !errors.Is(err, modules.ErrMissingDependency) {
		t.Fatalf("an unresolvable dependency booted: %v", err)
	}

	// And the failing plugin's type is named, because a composition root
	// with twenty entries is otherwise a search.
	dup, err := host.RegistryOf(plain{mod("a")}, plain{mod("a")})
	if !errors.Is(err, modules.ErrDuplicate) {
		t.Fatalf("a duplicate booted: %v (%v)", err, dup)
	}
}

// Providers exists so a composition root declares its plugins once. Listing
// them twice is how one list ends up with a module the other does not.
func TestProvidersCarriesEveryPluginInOrder(t *testing.T) {
	all := plugins()
	providers := host.Providers(all...)
	if len(providers) != len(all) {
		t.Fatalf("got %d providers for %d plugins", len(providers), len(all))
	}
	// Compared by what each one declares rather than with ==, because a
	// plugin struct holding a slice is not comparable and == panics on it —
	// which is itself worth knowing: a composition root cannot deduplicate
	// its plugin list with a map.
	for i := range all {
		plugin, ok := providers[i].(host.Plugin)
		if !ok {
			t.Fatalf("provider %d is not a Plugin", i)
		}
		if plugin.Module().Name != all[i].Module().Name {
			t.Errorf("provider %d is %q, want %q", i,
				plugin.Module().Name, all[i].Module().Name)
		}
	}
}
