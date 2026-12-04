package modules_test

import (
	"slices"
	"testing"

	"github.com/lemmego/modules"
)

func withNav(name string, items ...modules.NavigationItem) modules.Module {
	m := mod(name)
	m.Navigation = items
	return m
}

// Three conditions interact here — is the module compiled in, is it enabled
// for this tenant, may this reader follow the link — and the interaction is
// what a table says clearly and an integration test does not.
func TestNavigationIsFilteredThreeWays(t *testing.T) {
	registry := registry(t,
		withNav("scheduling",
			modules.NavigationItem{Label: "Shifts", Href: "/shifts", Permission: "scheduling.view"},
			modules.NavigationItem{Label: "Rota", Href: "/rota"}),
		withNav("payroll",
			modules.NavigationItem{Label: "Payslips", Href: "/payslips", Permission: "payroll.view"}),
	)
	core := modules.Module{Name: "settings", Title: "Settings", Description: "x", Core: true,
		Navigation: []modules.NavigationItem{{Label: "Settings", Href: "/settings"}}}
	if err := registry.Add(core); err != nil {
		t.Fatal(err)
	}

	allow := func(codes ...string) func(string) bool {
		return func(code string) bool { return slices.Contains(codes, code) }
	}

	for _, c := range []struct {
		name   string
		set    modules.Set
		allows func(string) bool
		want   []string
	}{
		{
			name: "a module that is off contributes nothing",
			set:  modules.NewSet("scheduling"), allows: allow("scheduling.view", "payroll.view"),
			want: []string{"Shifts", "Rota", "Settings"},
		},
		{
			name: "a permission the reader lacks hides that link and not its siblings",
			set:  modules.NewSet("scheduling"), allows: allow(),
			want: []string{"Rota", "Settings"},
		},
		{
			name: "core is on whatever the set says",
			set:  modules.NewSet(), allows: allow(),
			want: []string{"Settings"},
		},
		{
			name: "everything on, everything allowed",
			set:  modules.NewSet("scheduling", "payroll"), allows: allow("scheduling.view", "payroll.view"),
			want: []string{"Payslips", "Shifts", "Rota", "Settings"},
		},
		{
			// Spelled out rather than left to be discovered: nil means no
			// authorization layer at all, which is right for a build that
			// has none and wrong for every build that does.
			name: "a nil predicate shows every gated link",
			set:  modules.NewSet("scheduling", "payroll"), allows: nil,
			want: []string{"Payslips", "Shifts", "Rota", "Settings"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, item := range registry.NavigationFor(c.set, c.allows) {
				got = append(got, item.Label)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("navigation = %v, want %v", got, c.want)
			}
		})
	}
}

// Every item says which module it came from, so a caller rendering a flat
// list can still group or badge it — and a value set by hand is overwritten
// rather than trusted, because a module naming somebody else's name would
// be a link that disappears when the wrong feature is switched off.
func TestNavigationStampsTheOwningModule(t *testing.T) {
	registry := registry(t, withNav("scheduling",
		modules.NavigationItem{Label: "Shifts", Href: "/shifts", Section: "Scheduling", Icon: "calendar-clock", Module: "payroll"}))

	items := registry.NavigationFor(modules.NewSet("scheduling"), nil)
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}
	if items[0].Module != "scheduling" {
		t.Errorf("item claims module %q, want %q", items[0].Module, "scheduling")
	}
	if items[0].Icon != "calendar-clock" {
		t.Errorf("item icon = %q, want %q", items[0].Icon, "calendar-clock")
	}
	if items[0].Section != "Scheduling" {
		t.Errorf("item section = %q, want %q", items[0].Section, "Scheduling")
	}
}

func TestDefaultTermsComeFromEveryModuleSorted(t *testing.T) {
	registry := modules.NewRegistry()
	withTerms := func(name string, terms ...modules.Term) modules.Module {
		m := mod(name)
		m.Terms = terms
		return m
	}
	if err := registry.Add(
		withTerms("scheduling", modules.Term{Key: "shift", Singular: "Shift", Plural: "Shifts"}),
		withTerms("attendance",
			modules.Term{Key: "worker", Singular: "Guard", Plural: "Guards"},
			modules.Term{Key: "duty", Singular: "Duty", Plural: "Duties"}),
	); err != nil {
		t.Fatal(err)
	}

	var keys []string
	for _, term := range registry.DefaultTerms() {
		keys = append(keys, term.Key)
	}
	// Sorted, so a snapshot is stable and adding a module does not reorder
	// somebody else's cache entry.
	if want := []string{"duty", "shift", "worker"}; !slices.Equal(keys, want) {
		t.Errorf("default term keys = %v, want %v", keys, want)
	}
}

func TestOverridesWinAndDefaultsSurvive(t *testing.T) {
	defaults := []modules.Term{
		{Key: "worker", Singular: "Worker", Plural: "Workers"},
		{Key: "site", Singular: "Site", Plural: "Sites"},
	}
	overrides := []modules.Term{
		{Key: "worker", Singular: "Guard", Plural: "Guards"},
	}

	merged := modules.TermsByKey(modules.MergeTerms(defaults, overrides))
	if merged["worker"].Singular != "Guard" {
		t.Errorf("the override did not win: %+v", merged["worker"])
	}
	if merged["site"].Singular != "Site" {
		t.Errorf("a term with no override was lost: %+v", merged["site"])
	}
	if len(merged) != 2 {
		t.Errorf("merged holds %d terms, want 2", len(merged))
	}

	// An override for a key no module declares is kept rather than dropped:
	// a module removed from a build should not silently delete the words a
	// tenant chose, because putting the module back would then lose them.
	extra := modules.TermsByKey(modules.MergeTerms(defaults,
		[]modules.Term{{Key: "patrol", Singular: "Round", Plural: "Rounds"}}))
	if extra["patrol"].Singular != "Round" {
		t.Error("an override for an undeclared key was dropped")
	}
}

// A reader's menu must not reorder itself when an unrelated module is
// added — which is what ordering by name alone does, and is why Weight
// exists.
func TestNavigationIsOrderedByWeightThenName(t *testing.T) {
	build := func(extra ...modules.Module) []string {
		r := modules.NewRegistry()
		weighted := func(name string, weight int, label string) modules.Module {
			m := withNav(name, modules.NavigationItem{Label: label, Href: "/" + name})
			m.Weight = weight
			return m
		}
		all := []modules.Module{
			weighted("scheduling", 10, "Shifts"),
			weighted("attendance", 20, "Timesheets"),
			weighted("payroll", 30, "Payslips"),
		}
		if err := r.Add(append(all, extra...)...); err != nil {
			t.Fatal(err)
		}
		var labels []string
		for _, item := range r.NavigationFor(modules.NewSet(namesOf(append(all, extra...))...), nil) {
			labels = append(labels, item.Label)
		}
		return labels
	}

	want := []string{"Shifts", "Timesheets", "Payslips"}
	if got := build(); !slices.Equal(got, want) {
		t.Fatalf("navigation = %v, want %v — weights are not ordering it", got, want)
	}

	// Add a module whose name sorts first and whose weight sorts last. Under
	// name ordering this would jump to the top of somebody's menu.
	aardvark := withNav("aardvark", modules.NavigationItem{Label: "Aardvark", Href: "/a"})
	aardvark.Weight = 99
	if got := build(aardvark); !slices.Equal(got, append(slices.Clone(want), "Aardvark")) {
		t.Errorf("navigation = %v; adding a module reordered the existing menu", got)
	}
}

// Two modules at the same weight fall back to the name, so the order is
// total rather than dependent on map iteration.
func TestEqualWeightsFallBackToTheName(t *testing.T) {
	r := registry(t,
		withNav("zulu", modules.NavigationItem{Label: "Zulu", Href: "/z"}),
		withNav("alpha", modules.NavigationItem{Label: "Alpha", Href: "/a"}))

	for range 20 {
		var labels []string
		for _, item := range r.NavigationFor(modules.NewSet("zulu", "alpha"), nil) {
			labels = append(labels, item.Label)
		}
		if want := []string{"Alpha", "Zulu"}; !slices.Equal(labels, want) {
			t.Fatalf("navigation = %v, want %v", labels, want)
		}
	}
}

func namesOf(all []modules.Module) []string {
	var out []string
	for _, m := range all {
		out = append(out, m.Name)
	}
	return out
}
