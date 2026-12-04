package host_test

import (
	"net/http"
	"testing"

	"github.com/lemmego/api/app"
	"github.com/lemmego/apptest"

	"github.com/lemmego/modules"
	"github.com/lemmego/modules/host"
)

func mod(name string) modules.Module {
	return modules.Module{Name: name, Title: name, Description: "The " + name + " module"}
}

// boot mounts one route per module behind RequireModule, with whatever set
// the test says and whether the middleware "ran" at all.
func boot(t *testing.T, set modules.Set, loaded bool, opts ...host.Options) *apptest.App {
	t.Helper()
	options := host.Options{
		SetOf: func(app.Context) (modules.Set, bool) { return set, loaded },
	}
	if len(opts) > 0 {
		options.Registry = opts[0].Registry
	}
	return apptest.New(t, apptest.WithRoutes(func(a app.App) {
		for _, name := range []string{"scheduling", "payroll", "settings"} {
			a.Router().Get("/"+name, host.RequireModule(name, options), func(c app.Context) error {
				return c.JSON(app.M{"ok": true})
			})
		}
		a.Router().Get("/enabled/{name}", func(c app.Context) error {
			return c.JSON(app.M{"enabled": host.Enabled(c, c.Param("name"), options)})
		})
	}))
}

// The whole point of the guard, and the reason it is 404 rather than 403: a
// tenant must not be able to read the sales catalogue off a status code.
func TestADisabledModuleAnswers404AndAnEnabledOne200(t *testing.T) {
	a := boot(t, modules.NewSet("scheduling"), true)

	for path, want := range map[string]int{
		"/scheduling": http.StatusOK,
		"/payroll":    http.StatusNotFound,
		"/settings":   http.StatusNotFound,
	} {
		res := a.Get(path).Send()
		if res.StatusCode != want {
			t.Errorf("%s answered %d, want %d", path, res.StatusCode, want)
		}
	}
}

// 404 and not 403, stated as its own assertion rather than inferred from the
// table above — because 403 is what somebody "fixing" this would reach for,
// and it would look like a working application.
func TestADisabledModuleIsNotForbidden(t *testing.T) {
	a := boot(t, modules.NewSet(), true)
	res := a.Get("/payroll").Send()
	if res.StatusCode == http.StatusForbidden {
		t.Fatal("a disabled module answered 403, which tells a tenant the feature " +
			"exists and it has not bought it")
	}
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("answered %d, want 404", res.StatusCode)
	}
}

// A set that was never loaded is a wiring mistake, and it must not be
// indistinguishable from the feature being switched off — that would send
// somebody to a settings screen to turn on something already on.
func TestAnUnloadedSetIsAnErrorAndNotA404(t *testing.T) {
	// The set handed over enables everything the routes ask for, with
	// "loaded" false. So this fails for the reason it claims rather than
	// because nothing was enabled.
	a := boot(t, modules.NewSet("scheduling", "payroll", "settings"), false)

	res := a.Get("/scheduling").Send()
	if res.StatusCode == http.StatusNotFound {
		t.Fatal("an unloaded set answered 404, which reads as a disabled module")
	}
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("answered %d, want 500", res.StatusCode)
	}
}

// Core is on whatever the set says, when the guard has been given the
// registry — so a stale cache entry cannot 404 the chassis.
func TestCoreIsEnabledEvenWhenTheSetOmitsIt(t *testing.T) {
	registry := modules.NewRegistry()
	settings := mod("settings")
	settings.Core = true
	if err := registry.Add(mod("scheduling"), mod("payroll"), settings); err != nil {
		t.Fatal(err)
	}

	a := boot(t, modules.NewSet(), true, host.Options{Registry: registry})
	if res := a.Get("/settings").Send(); res.StatusCode != http.StatusOK {
		t.Errorf("a core module answered %d with an empty set, want 200", res.StatusCode)
	}
	// And an optional one is still off, so the registry is not simply
	// allowing everything.
	if res := a.Get("/payroll").Send(); res.StatusCode != http.StatusNotFound {
		t.Errorf("an optional module answered %d with an empty set, want 404", res.StatusCode)
	}
}

// Without a registry the set is taken literally, which is correct for a set
// the application already unioned — and is the behaviour that makes the
// Registry option an addition rather than a requirement.
func TestWithoutARegistryTheSetIsLiteral(t *testing.T) {
	a := boot(t, modules.NewSet("payroll"), true)
	if res := a.Get("/settings").Send(); res.StatusCode != http.StatusNotFound {
		t.Errorf("settings answered %d with no registry and an unnamed module, want 404", res.StatusCode)
	}
	if res := a.Get("/payroll").Send(); res.StatusCode != http.StatusOK {
		t.Errorf("payroll answered %d, want 200", res.StatusCode)
	}
}

// Enabled is the varying half of the same question, for a handler or a
// template that wants to show less rather than refuse.
func TestEnabledAnswersWithoutRefusing(t *testing.T) {
	a := boot(t, modules.NewSet("scheduling"), true)

	for name, want := range map[string]bool{"scheduling": true, "payroll": false} {
		res := a.Get("/enabled/" + name).Send()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s answered %d, want 200 — Enabled must not refuse", name, res.StatusCode)
		}
		res.AssertJSONPath("enabled", want)
	}
}

// An unloaded set answers false rather than panicking or claiming the module
// is on, because a shell rendering a menu must degrade to showing less.
func TestEnabledIsFalseWhenNothingWasLoaded(t *testing.T) {
	a := boot(t, modules.NewSet("scheduling"), false)
	res := a.Get("/enabled/scheduling").Send()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("answered %d, want 200", res.StatusCode)
	}
	res.AssertJSONPath("enabled", false)
}

// WithSet and SetFrom are the default path, and they have to agree — the
// Options.SetOf hook exists for an application that keeps the set elsewhere,
// not as the only way in.
func TestHostCanSupplyDistinctWebAndAPIMiddleware(t *testing.T) {
	var webCalls, apiCalls int
	guards := host.Guards{
		Middleware: []app.Handler{func(c app.Context) error {
			webCalls++
			return c.Next()
		}},
		APIMiddleware: []app.Handler{func(c app.Context) error {
			apiCalls++
			return c.Next()
		}},
	}
	a := apptest.New(t, apptest.WithRoutes(func(a app.App) {
		admin := a.Router().Group("/admin")
		admin.UseBefore(guards.Middleware...)
		admin.Get("/", func(c app.Context) error {
			return c.JSON(app.M{"ok": true})
		})
		api := a.Router().Group("/api")
		api.UseBefore(guards.APIMiddleware...)
		api.Get("/", func(c app.Context) error {
			return c.JSON(app.M{"ok": true})
		})
	}))

	if response := a.Get("/admin").Send(); response.StatusCode != http.StatusOK {
		t.Fatalf("web route answered %d, want 200", response.StatusCode)
	}
	if response := a.Get("/api").Send(); response.StatusCode != http.StatusOK {
		t.Fatalf("API route answered %d, want 200", response.StatusCode)
	}
	if webCalls != 1 || apiCalls != 1 {
		t.Fatalf("web middleware ran %d times and API middleware ran %d times, want one each", webCalls, apiCalls)
	}
}

func TestWithSetAndSetFromAgree(t *testing.T) {
	a := apptest.New(t, apptest.WithRoutes(func(a app.App) {
		a.Router().Get("/names", func(c app.Context) error {
			request := c.Request()
			c.SetRequest(request.WithContext(
				host.WithSet(request.Context(), modules.NewSet("scheduling", "payroll"))))
			set, loaded := host.SetFrom(c)
			return c.JSON(app.M{"loaded": loaded, "names": set.Names()})
		})
		a.Router().Get("/missing", func(c app.Context) error {
			_, loaded := host.SetFrom(c)
			return c.JSON(app.M{"loaded": loaded})
		})
	}))

	a.Get("/names").Send().AssertJSONPath("loaded", true)
	// And a request nobody wrote to says so, which is the distinction every
	// guard above depends on.
	a.Get("/missing").Send().AssertJSONPath("loaded", false)
}
