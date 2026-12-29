package provider

import (
	"context"
	"errors"
	"net"
	"reflect"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/emailcheck"
)

func TestConfigFromEnvDefaults(t *testing.T) {
	env := config.MapEnv(nil)
	cfg := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, DefaultConfig()) {
		t.Errorf("config = %+v, want %+v", cfg, DefaultConfig())
	}
	want := Config{DNS: true, Timeout: 2 * time.Second, CacheTTL: time.Hour, NegativeCacheTTL: 10 * time.Minute}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("defaults = %+v, want %+v", cfg, want)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

func TestConfigFromEnvReadsEveryVariable(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"EMAILCHECK_ALLOW":              "partner.example, mailinator.com",
		"EMAILCHECK_BLOCK":              "burner.example",
		"EMAILCHECK_MX_HOSTS":           "true",
		"EMAILCHECK_DNS":                "false",
		"EMAILCHECK_DNS_TIMEOUT":        "500ms",
		"EMAILCHECK_CACHE_TTL":          "30m",
		"EMAILCHECK_NEGATIVE_CACHE_TTL": "0s",
	})
	cfg := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	want := Config{
		Allow: []string{"partner.example", "mailinator.com"}, Block: []string{"burner.example"},
		MXHosts: true, DNS: false, Timeout: 500 * time.Millisecond, CacheTTL: 30 * time.Minute,
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("config = %+v, want %+v", cfg, want)
	}
}

// A variable that is present and empty is unset, so a stray line in .env
// keeps the default rather than turning the lookups off.
func TestAnEmptyVariableIsUnset(t *testing.T) {
	env := config.MapEnv(map[string]string{"EMAILCHECK_DNS": "", "EMAILCHECK_DNS_TIMEOUT": " ", "EMAILCHECK_ALLOW": ""})
	cfg := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, DefaultConfig()) {
		t.Errorf("config = %+v, want the defaults", cfg)
	}
}

// Every unusable value is reported at boot, all at once.
func TestUnusableValuesAreBootProblems(t *testing.T) {
	a := app.Configure(app.WithEnv(map[string]string{
		"EMAILCHECK_ALLOW":              "ok.example,not a domain",
		"EMAILCHECK_BLOCK":              "bad!domain",
		"EMAILCHECK_MX_HOSTS":           "sometimes",
		"EMAILCHECK_DNS_TIMEOUT":        "2",
		"EMAILCHECK_CACHE_TTL":          "-1m",
		"EMAILCHECK_NEGATIVE_CACHE_TTL": "-1m",
	}))
	a.WithProviders([]app.Provider{&Provider{}})
	err := a.Boot()
	var problems config.Problems
	if !errors.As(err, &problems) {
		t.Fatalf("Boot() = %v, want problems", err)
	}
	keys := map[string]bool{}
	for _, p := range problems {
		keys[p.Key] = true
	}
	for _, key := range []string{"EMAILCHECK_ALLOW", "EMAILCHECK_BLOCK", "EMAILCHECK_MX_HOSTS",
		"EMAILCHECK_DNS_TIMEOUT", "EMAILCHECK_CACHE_TTL", "EMAILCHECK_NEGATIVE_CACHE_TTL"} {
		if !keys[key] {
			t.Errorf("no problem for %s; got %v", key, problems)
		}
	}
}

type noMailResolver struct{}

func (noMailResolver) LookupMX(context.Context, string) ([]*net.MX, error) {
	return []*net.MX{{Host: "."}}, nil
}
func (noMailResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) { return nil, nil }

// Booted, the provider's Checker is in the container and on every context the
// application hands out, configured from the environment, the Configure hook
// and the provider's resolver.
func TestTheCheckerIsOnTheApplicationsContexts(t *testing.T) {
	var seen []string
	p := &Provider{
		Resolver: noMailResolver{},
		Configure: func(cfg *Config, _ *app.ConfigContext) {
			seen = cfg.Block
			cfg.Allow = append(cfg.Allow, "partner.example")
		},
	}
	a := app.Configure(app.WithEnv(map[string]string{"EMAILCHECK_BLOCK": "burner.example"}))
	a.WithProviders([]app.Provider{p})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0] != "burner.example" {
		t.Errorf("the hook saw Block %v, want EMAILCHECK_BLOCK's", seen)
	}

	checker, ok := Get(a)
	if !ok {
		t.Fatal("no Checker was registered")
	}
	ctx := app.ContextWithApp(context.Background(), a)
	if emailcheck.From(ctx) != checker {
		t.Fatal("the application's contexts do not carry its Checker")
	}

	if ok, key, _ := emailcheck.NotDisposable(ctx)("ada@burner.example"); ok || key != emailcheck.KeyDisposable {
		t.Errorf("EMAILCHECK_BLOCK's domain passed (%v, %q)", ok, key)
	}
	if ok, _, _ := emailcheck.NotDisposable(ctx)("ada@sub.partner.example"); !ok {
		t.Error("the hook's Allow entry did not pass")
	}
	if ok, key, _ := emailcheck.ReceivesMail(ctx)("ada@anything.example"); ok || key != emailcheck.KeyNoMail {
		t.Errorf("the provider's resolver was not used (%v, %q)", ok, key)
	}
}

// EMAILCHECK_DNS=false is how a test suite keeps ReceivesMail off the network.
func TestDNSOffPassesEveryAddress(t *testing.T) {
	a := app.Configure(app.WithEnv(map[string]string{"EMAILCHECK_DNS": "false"}))
	a.WithProviders([]app.Provider{&Provider{Resolver: noMailResolver{}}})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	ctx := app.ContextWithApp(context.Background(), a)
	if ok, key, _ := emailcheck.ReceivesMail(ctx)("ada@anything.example"); !ok {
		t.Errorf("with DNS off the rule failed with %q", key)
	}
}

func TestZeroCacheLifetimesTurnTheCacheOff(t *testing.T) {
	cfg := DefaultConfig()
	cfg.CacheTTL, cfg.NegativeCacheTTL = 0, 0
	opts := cfg.Options(nil)
	if opts.CacheTTL >= 0 || opts.NegativeCacheTTL >= 0 {
		t.Errorf("zero lifetimes became %v and %v; the Checker reads zero as its default and negative as off",
			opts.CacheTTL, opts.NegativeCacheTTL)
	}
}
