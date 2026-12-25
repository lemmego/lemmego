package authz

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/auth"
)

// Defined at package level, as an application defines its abilities: Define
// runs once, at init, and a second definition of a name panics.
var (
	launchPublish = Define("launch.publish", ownLaunch())
	launchArchive = DefineGate("launch.archive", func(c app.Context, u *user) Decision {
		if u.ID == "1" {
			return Allow()
		}
		return Deny("only the first user archives")
	})
)

// bootDefined serves the typed checks, and the same abilities by name.
func bootDefined(t *testing.T, policies func(*Registry)) *apptest.App {
	t.Helper()
	return apptest.New(t,
		apptest.WithProviders(authProvider(), &Provider{Policies: policies}),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/publish", auth.OptionalAuth, func(c app.Context) error {
				if err := launchPublish.Authorize(c, adaLaunch()); err != nil {
					return err
				}
				return c.JSON(app.M{"ok": true})
			})
			a.Router().Get("/publish/can", auth.OptionalAuth, func(c app.Context) error {
				return c.JSON(app.M{
					"typed":    launchPublish.Can(c, adaLaunch()),
					"by_name":  Can(c, "launch.publish", adaLaunch()),
					"reason":   launchPublish.Explain(c, adaLaunch()).Reason,
					"archive":  launchArchive.Allowed(c),
					"gate_err": errText(launchArchive.Authorize(c)),
				})
			})
			// The name still works where a string is wanted: route middleware.
			a.Router().Post("/archive", auth.Protected, Gated(launchArchive.Name()), func(c app.Context) error {
				return c.JSON(app.M{"archived": true})
			})
		}),
	)
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// A defined ability is checked through its value — the resource's type is
// the compiler's to check — and answers exactly as a registered one does:
// 200 for the owner, 403 with the rule's reason for anybody else, 401 for
// nobody.
func TestADefinedAbilityAuthorizesThroughItsValue(t *testing.T) {
	a := bootDefined(t, nil)

	a.Get("/publish").ActingAs("1").Send().AssertStatus(http.StatusOK)
	a.Get("/publish").ActingAs("2").Send().
		AssertStatus(http.StatusForbidden).
		AssertSee("you do not own this")
	a.Get("/publish").Send().AssertStatus(http.StatusUnauthorized)

	a.Get("/publish/can").ActingAs("1").Send().AssertStatus(http.StatusOK).
		AssertJSONPath("typed", true).
		AssertJSONPath("by_name", true).
		AssertJSONPath("archive", true).
		AssertJSONPath("gate_err", "")
	a.Get("/publish/can").ActingAs("2").Send().AssertStatus(http.StatusOK).
		AssertJSONPath("typed", false).
		AssertJSONPath("by_name", false).
		AssertJSONPath("archive", false).
		AssertJSONPath("gate_err", "forbidden: only the first user archives")

	a.Post("/archive").ActingAs("1").Send().AssertStatus(http.StatusOK)
	a.Post("/archive").ActingAs("2").Send().AssertStatus(http.StatusForbidden)
}

// Before hooks and observers apply to a defined ability as to any other:
// the administrator escape hatch is still one place, and a debugger still
// sees every decision.
func TestADefinedAbilityGoesThroughBeforeAndObservers(t *testing.T) {
	var seen []string
	a := bootDefined(t, func(r *Registry) {
		Before(r, func(c app.Context, u *user) (Decision, bool) {
			if u.IsAdmin {
				return Allow(), true
			}
			return Decision{}, false
		})
		r.Observe(func(_ context.Context, o Observation) {
			seen = append(seen, o.Ability)
		})
	})

	a.Get("/publish").ActingAs("9").Send().AssertStatus(http.StatusOK)
	a.Get("/publish").ActingAs("2").Send().AssertStatus(http.StatusForbidden)
	if !slices.Equal(seen, []string{"launch.publish", "launch.publish"}) {
		t.Fatalf("observed %v", seen)
	}
}

// Define records the ability, so the registry lists it and a second rule
// under the same name — defined or registered — is refused at boot rather
// than enforced on some days and not others.
func TestADefinedAbilityIsListedAndItsNameIsTaken(t *testing.T) {
	r := NewRegistry()
	names := r.Abilities()
	if !slices.Contains(names, "launch.publish") || !slices.Contains(names, "launch.archive") {
		t.Fatalf("Abilities() = %v, want the defined ones", names)
	}

	mustPanic := func(what string, fn func()) {
		t.Helper()
		defer func() {
			p := recover()
			if p == nil || !strings.Contains(p.(string), "launch.publish") {
				t.Fatalf("%s: panic %v, want one naming launch.publish", what, p)
			}
		}()
		fn()
	}
	mustPanic("Register", func() { Register(r, "launch.publish", ownLaunch()) })
	mustPanic("Define", func() { Define("launch.publish", ownLaunch()) })
}

// With no registry a typed check behaves as a string one: Can is false, and
// Authorize is the application's misconfiguration, a 500.
func TestADefinedAbilityWithoutARegistry(t *testing.T) {
	a := apptest.New(t,
		apptest.WithProviders(authProvider()),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/publish", auth.OptionalAuth, func(c app.Context) error {
				if launchPublish.Can(c, adaLaunch()) {
					return c.JSON(app.M{"can": true})
				}
				return launchPublish.Authorize(c, adaLaunch())
			})
		}),
	)
	a.Get("/publish").ActingAs("1").Send().AssertStatus(http.StatusInternalServerError)
}
