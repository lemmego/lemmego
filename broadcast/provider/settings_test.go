package provider_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/broadcast"
	bprovider "lemmego.org/broadcast/provider"
	"lemmego.org/config"
)

func problemKeys(t *testing.T, err error) map[string]config.Problem {
	t.Helper()
	keys := map[string]config.Problem{}
	if err == nil {
		return keys
	}
	var problems config.Problems
	if !errors.As(err, &problems) {
		t.Fatalf("error = %T %v, want config.Problems", err, err)
	}
	for _, p := range problems {
		keys[p.Key] = p
	}
	return keys
}

func TestSettingsFromEnvReadsEveryVariable(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"BROADCAST_ALLOWED_ORIGINS": "https://one.test, https://two.test",
		"BROADCAST_BUS":             "Redis",
		"BROADCAST_HEARTBEAT":       "25s",
		"BROADCAST_REDIS_ADDR":      "bus.internal:6390",
		"BROADCAST_REDIS_PASSWORD":  "hunter2",
		"BROADCAST_REDIS_DB":        "5",
		"BROADCAST_REDIS_PREFIX":    "acme:",
		"BROADCAST_REDIS_POOL_SIZE": "8",
	})
	s := bprovider.SettingsFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.AllowedOrigins, []string{"https://one.test", "https://two.test"}) || s.Bus != "redis" || s.Heartbeat != 25*time.Second ||
		s.Redis != (bprovider.RedisSettings{Addr: "bus.internal:6390", Password: "hunter2", DB: 5, Prefix: "acme:", PoolSize: 8}) {
		t.Errorf("settings = %+v", s)
	}
	if err := s.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}

	// With no BROADCAST_REDIS_ADDR the bus shares the application's Redis,
	// but keeps a database of its own.
	shared := bprovider.SettingsFromEnv(config.MapEnv(map[string]string{"REDIS_HOST": "10.0.0.7", "REDIS_PASSWORD": "shared", "REDIS_DB": "0"}))
	if shared.Redis.Addr != "10.0.0.7:6379" || shared.Redis.Password != "shared" || shared.Redis.DB != 2 {
		t.Errorf("redis = %+v, want the shared connection on database 2", shared.Redis)
	}
}

func TestSettingsProblems(t *testing.T) {
	env := config.MapEnv(map[string]string{"BROADCAST_BUS": "kafka", "BROADCAST_REDIS_DB": "two", "BROADCAST_HEARTBEAT": "20"})
	bprovider.SettingsFromEnv(env)
	ps := problemKeys(t, env.Err())
	for _, key := range []string{"BROADCAST_BUS", "BROADCAST_REDIS_DB", "BROADCAST_HEARTBEAT"} {
		if _, ok := ps[key]; !ok {
			t.Errorf("no problem for %s; got %v", key, ps)
		}
	}

	s := bprovider.DefaultSettings()
	s.Bus = bprovider.BusRedis
	s.Heartbeat = 500 * time.Millisecond
	ps = problemKeys(t, s.Validate())
	for _, key := range []string{"BROADCAST_ALLOWED_ORIGINS", "BROADCAST_REDIS_PREFIX", "BROADCAST_HEARTBEAT"} {
		if _, ok := ps[key]; !ok {
			t.Errorf("no problem for %s; got %v", key, ps)
		}
	}
}

func bootWith(t *testing.T, env map[string]string, p *bprovider.Provider, opts ...app.OptFunc) (app.App, error) {
	t.Helper()
	engine := app.Configure(append([]app.OptFunc{app.WithEnv(env)}, opts...)...)
	engine.WithProviders([]app.Provider{p})
	err := engine.Boot()
	if err == nil {
		t.Cleanup(func() { p.Hub().Close() })
	}
	return engine, err
}

// The allowlist is the application's own URL unless something says
// otherwise, and defaults < env < Configure < overrides.
func TestTheAllowlistDefaultsToTheAppURLAndHooksWin(t *testing.T) {
	a, err := bootWith(t, map[string]string{"APP_URL": "https://productshore.test", "BROADCAST_ALLOWED_ORIGINS": ""}, &bprovider.Provider{})
	if err != nil {
		t.Fatal(err)
	}
	if got := app.Get[*bprovider.Settings](a).AllowedOrigins; !slices.Equal(got, []string{"https://productshore.test"}) {
		t.Errorf("allowlist = %v, want APP_URL", got)
	}

	var seen []string
	a, err = bootWith(t,
		map[string]string{"APP_URL": "https://productshore.test", "BROADCAST_ALLOWED_ORIGINS": "https://env.test"},
		&bprovider.Provider{Configure: func(s *bprovider.Settings, _ *app.ConfigContext) {
			seen = s.AllowedOrigins
			s.AllowedOrigins = append(s.AllowedOrigins, "https://hook.test")
			s.Redis.DB = 7
		}},
		app.WithOverride(func(s *bprovider.Settings) { s.Redis.DB = 9 }),
	)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(seen, []string{"https://env.test"}) {
		t.Errorf("the hook saw %v, want the environment's", seen)
	}
	got := app.Get[*bprovider.Settings](a)
	if !slices.Equal(got.AllowedOrigins, []string{"https://env.test", "https://hook.test"}) || got.Redis.DB != 9 {
		t.Errorf("resolved = %+v", got)
	}
}

// BROADCAST_BUS=redis builds the redis bus from the settings — proved here
// by its refusing to boot against an address nothing listens on — and
// BusFor still has the last word.
func TestTheBusComesFromTheSettingsUnlessBusForSaysOtherwise(t *testing.T) {
	env := map[string]string{"BROADCAST_BUS": "redis", "BROADCAST_REDIS_ADDR": "127.0.0.1:1", "BROADCAST_REDIS_PREFIX": "test:"}
	_, err := bootWith(t, env, &bprovider.Provider{})
	if err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("boot = %v, want the redis bus built and found unreachable", err)
	}

	built := false
	_, err = bootWith(t, env, &bprovider.Provider{BusFor: func(app.App) (broadcast.Bus, error) {
		built = true
		return broadcast.NewMemoryBus(), nil
	}})
	if err != nil || !built {
		t.Fatalf("boot = %v, BusFor called = %v; BusFor must override BROADCAST_BUS", err, built)
	}
}
