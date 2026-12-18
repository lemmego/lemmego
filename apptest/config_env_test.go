package apptest

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
)

// nameRoute answers with the APP_NAME the application serving it was given.
func nameRoute(a app.App) {
	a.Router().Get("/name", func(c app.Context) error {
		return c.JSON(app.M{"name": app.ConfigFrom(c.RequestContext()).Name, "production": c.App().InProduction()})
	})
}

func TestWithEnvIsPerAppAndNeverTouchesTheProcess(t *testing.T) {
	before, hadBefore := os.LookupEnv("APP_NAME")
	for _, name := range []string{"alpha", "beta", "gamma", "delta"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := New(t, WithoutChdir(), WithEnv(map[string]string{"APP_NAME": name}), WithRoutes(nameRoute))
			if got := a.App().AppConfig().Name; got != name {
				t.Fatalf("AppConfig().Name = %q, want %q", got, name)
			}
			a.Get("/name").Send().AssertStatus(200).AssertJSONPath("name", name)
			if after, ok := os.LookupEnv("APP_NAME"); after != before || ok != hadBefore {
				t.Fatalf("APP_NAME in the process is %q, was %q", after, before)
			}
		})
	}
}

func TestInProductionFollowsAPP_ENVFromWithEnv(t *testing.T) {
	production := New(t, WithoutChdir(), WithEnv(map[string]string{"APP_ENV": "production"}), WithRoutes(nameRoute))
	if !production.App().InProduction() {
		t.Fatalf("InProduction() = false with APP_ENV=production (Env %q)", production.App().AppConfig().Env)
	}
	production.Get("/name").Send().AssertJSONPath("production", true)

	local := New(t, WithoutChdir(), WithEnv(map[string]string{"APP_ENV": "local"}))
	if local.App().InProduction() {
		t.Fatal("an App given APP_ENV=local is in production")
	}
}

type billingSettings struct {
	StripeKey string
	Trial     int
}

func TestWithSettingsAndOverride(t *testing.T) {
	a := New(t, WithoutChdir(),
		WithEnv(map[string]string{"STRIPE_KEY": "sk_test", "TRIAL_DAYS": "14"}),
		WithSettings(func(env *config.Env) billingSettings {
			return billingSettings{StripeKey: env.Require("STRIPE_KEY"), Trial: env.Int("TRIAL_DAYS", 30)}
		}),
		Override(func(s *billingSettings) { s.Trial = 7 }),
		Override(func(cfg *app.Config) { cfg.URL = "https://acme.example.test" }),
	)
	settings := app.GetFrom[*billingSettings](a.Ctx())
	if settings.StripeKey != "sk_test" || settings.Trial != 7 {
		t.Fatalf("settings = %+v, want the env value and the override", settings)
	}
	if got := a.App().AppConfig().URL; got != "https://acme.example.test" {
		t.Fatalf("URL = %q, want the override", got)
	}
}

// TestNewFailsWithTheProblemList boots, in a child process, an App whose
// configuration has problems, because New ends the test with t.Fatalf.
func TestNewFailsWithTheProblemList(t *testing.T) {
	const childEnv = "LEMMEGO_APPTEST_PROBLEMS_CHILD"
	if os.Getenv(childEnv) == "1" {
		type neverResolved struct{}
		New(t, WithoutChdir(),
			WithEnv(map[string]string{"APP_PORT": "54x2", "STRIPE_KEY": ""}),
			WithSettings(func(env *config.Env) billingSettings { return billingSettings{StripeKey: env.Require("STRIPE_KEY")} }),
			Override(func(*neverResolved) {}),
		)
		return
	}
	child := exec.Command(os.Args[0], "-test.run", "^"+t.Name()+"$", "-test.v")
	child.Env = append(os.Environ(), childEnv+"=1")
	var output bytes.Buffer
	child.Stdout, child.Stderr = &output, &output
	err := child.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("the child passed although its configuration has problems: %v\n%s", err, output.String())
	}
	for _, want := range []string{"apptest: 3 settings need fixing:", `APP_PORT="54x2"`, "STRIPE_KEY", "required and not set", "neverResolved", "[overrides]"} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, output.String())
		}
	}
	if strings.Contains(output.String(), "apptest: boot:") {
		t.Fatalf("problems were reported as a boot error:\n%s", output.String())
	}
}
