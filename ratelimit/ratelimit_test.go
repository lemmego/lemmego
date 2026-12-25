package ratelimit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/cache"
	_ "lemmego.org/cache/store/memory"
)

// The provider is configured in code rather than through CACHE_*, so the test
// does not depend on what the environment running it says.
func cacheProvider() app.Provider {
	return &cache.Provider{Configure: func(cfg *cache.Config, _ *app.ConfigContext) {
		cfg.Driver = "memory"
		cfg.Prefix = "ratelimit_test:"
		cfg.Codec = "json"
	}}
}

func appEnv() map[string]string {
	return map[string]string{"APP_NAME": "ratelimit", "APP_ENV": "test", "APP_PORT": "0"}
}

func boot(t *testing.T, opts *Opts) *apptest.App {
	t.Helper()
	return apptest.New(t,
		apptest.WithEnv(appEnv()),
		apptest.WithProviders(cacheProvider()),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/limited", Middleware(opts), func(c app.Context) error {
				return c.JSON(app.M{"ok": true})
			})
		}),
	)
}

// The counter has to persist across requests, which is the whole job.
func TestTheLimitIsEnforcedAcrossRequests(t *testing.T) {
	a := boot(t, &Opts{Limit: 3, Window: time.Minute, Key: func(app.Context) string {
		return "fixed-key-" + t.Name()
	}})

	for i := 1; i <= 3; i++ {
		a.Get("/limited").Send().AssertStatus(http.StatusOK)
	}
	a.Get("/limited").Send().AssertStatus(http.StatusTooManyRequests)
}

// Retry-After is not a courtesy. Without it a client that retries
// immediately turns one refusal into a tight loop, and the limiter becomes
// the load it was meant to prevent.
func TestARefusalSaysWhenToRetry(t *testing.T) {
	a := boot(t, &Opts{Limit: 1, Window: 90 * time.Second, Key: func(app.Context) string {
		return "retry-after-" + t.Name()
	}})

	a.Get("/limited").Send().AssertStatus(http.StatusOK)
	res := a.Get("/limited").Send().AssertStatus(http.StatusTooManyRequests)

	header := res.Header.Get("Retry-After")
	seconds, err := strconv.Atoi(header)
	if err != nil {
		t.Fatalf("Retry-After = %q, want an integer", header)
	}
	if seconds < 1 || seconds > 90 {
		t.Errorf("Retry-After = %d, want between 1 and the window", seconds)
	}
}

// Two callers must not share a budget.
func TestCallersAreLimitedSeparately(t *testing.T) {
	var caller string
	a := apptest.New(t,
		apptest.WithEnv(appEnv()),
		apptest.WithProviders(cacheProvider()),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/limited",
				Middleware(&Opts{Limit: 1, Window: time.Minute, Key: func(app.Context) string {
					return "separate-" + t.Name() + "-" + caller
				}}),
				func(c app.Context) error { return c.JSON(app.M{"ok": true}) })
		}),
	)

	caller = "ada"
	a.Get("/limited").Send().AssertStatus(http.StatusOK)
	a.Get("/limited").Send().AssertStatus(http.StatusTooManyRequests)

	// A different caller starts fresh.
	caller = "grace"
	a.Get("/limited").Send().AssertStatus(http.StatusOK)
}

// The window must roll, or a limiter is a permanent ban.
func TestTheWindowRolls(t *testing.T) {
	a := boot(t, &Opts{Limit: 1, Window: 100 * time.Millisecond, Key: func(app.Context) string {
		return "rolling-" + t.Name()
	}})

	a.Get("/limited").Send().AssertStatus(http.StatusOK)
	a.Get("/limited").Send().AssertStatus(http.StatusTooManyRequests)

	// Two windows' worth, so the test does not race the boundary.
	time.Sleep(220 * time.Millisecond)
	a.Get("/limited").Send().AssertStatus(http.StatusOK)
}

// A limiter is a safety belt. A broken safety belt must not stop the car:
// refusing everything because the cache is unreachable turns a cache outage
// into a total outage.
//
// cache.Global is process-wide and every other test in this package installs
// one, so it has to be removed explicitly — a test cannot un-configure the
// cache simply by omitting the provider.
func TestACacheFailureAllowsTheRequest(t *testing.T) {
	previous := cache.Global()
	cache.SetGlobal(nil)
	t.Cleanup(func() { cache.SetGlobal(previous) })

	ctx := context.Background()

	// Well past any limit: with no cache there is no counter, so every call
	// must still be allowed.
	for i := 0; i < 5; i++ {
		allowed, _, err := Allow(ctx, "no-cache", 1, time.Minute)
		if !allowed {
			t.Fatalf("call %d was refused with no cache available", i+1)
		}
		if err == nil {
			t.Error("Allow reported no error despite having no cache; the caller cannot tell it is unprotected")
		}
	}
}

// A limit of zero refuses everything, which is a usable way to turn a feature
// off. A window of zero cannot be enforced and must not refuse.
func TestDegenerateLimits(t *testing.T) {
	ctx := context.Background()

	if allowed, _, _ := Allow(ctx, "zero-limit", 0, time.Minute); allowed {
		t.Error("a limit of 0 allowed a request")
	}
	if allowed, _, _ := Allow(ctx, "zero-window", 10, 0); !allowed {
		t.Error("a window of 0 refused a request")
	}
}

// X-Forwarded-For is client-supplied. Trusting it unconditionally lets anyone
// bypass an IP limit by sending a different value on every request, which is
// worse than having no limiter.
func TestForwardedHeadersAreIgnoredUnlessProxyIsTrusted(t *testing.T) {
	t.Cleanup(func() { TrustProxy(false) })

	a := apptest.New(t,
		apptest.WithEnv(appEnv()),
		apptest.WithProviders(cacheProvider()),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/ip", func(c app.Context) error {
				return c.JSON(app.M{"ip": ClientIP(c)})
			})
		}),
	)

	TrustProxy(false)
	untrusted := a.Get("/ip").Header("X-Forwarded-For", "1.2.3.4").Send().
		AssertStatus(http.StatusOK).JSONValue("ip")
	if untrusted == "1.2.3.4" {
		t.Error("X-Forwarded-For was believed without TrustProxy, so any IP limit is bypassable")
	}

	TrustProxy(true)
	trusted := a.Get("/ip").Header("X-Forwarded-For", "1.2.3.4, 10.0.0.1").Send().
		AssertStatus(http.StatusOK).JSONValue("ip")
	if trusted != "1.2.3.4" {
		t.Errorf("with TrustProxy the client IP = %v, want the left-most entry", trusted)
	}
}

func TestTrimAndIndexHelpers(t *testing.T) {
	if got := trimSpace("  1.2.3.4\t"); got != "1.2.3.4" {
		t.Errorf("trimSpace = %q", got)
	}
	if got := indexByte("a,b", ','); got != 1 {
		t.Errorf("indexByte = %d", got)
	}
	if got := indexByte("ab", ','); got != -1 {
		t.Errorf("indexByte with no match = %d", got)
	}
}

// TestTwoRoutesWithOneWindowDoNotShareACounter is the bug this guards.
//
// PerUser used to key on the caller alone, and the window slot is part of the
// stored key — so every PerUser limit with the same window length counted
// into one number while each route compared it against its own threshold. In
// the application this was found in, nine routes shared an hourly bucket: a
// 120-an-hour feed limit and a 3-an-hour "resend my verification email"
// among them. Reading the feed six times locked the account out of confirming
// its own address, and the refusal quoted a limit of 3 against a counter it
// had not moved.
func TestTwoRoutesWithOneWindowDoNotShareACounter(t *testing.T) {
	a := apptest.New(t,
		apptest.WithEnv(appEnv()),
		apptest.WithProviders(cacheProvider()),
		apptest.WithRoutes(func(a app.App) {
			// Same caller, same window length, different thresholds — which
			// is exactly the shape that broke.
			a.Router().Get("/busy",
				Middleware(PerUser(5, time.Hour)),
				func(c app.Context) error { return c.JSON(app.M{"ok": true}) })
			a.Router().Get("/scarce",
				Middleware(PerUser(1, time.Hour)),
				func(c app.Context) error { return c.JSON(app.M{"ok": true}) })
		}),
	)

	// Spend the generous route's budget.
	for i := 0; i < 5; i++ {
		a.Get("/busy").Send().AssertStatus(http.StatusOK)
	}
	a.Get("/busy").Send().AssertStatus(http.StatusTooManyRequests)

	// The scarce route still has its one.
	a.Get("/scarce").Send().AssertStatus(http.StatusOK)
	a.Get("/scarce").Send().AssertStatus(http.StatusTooManyRequests)
}

// The same, for an anonymous caller: /login at 5 a minute must not be spent
// by /search at 30 a minute.
func TestPerIPDoesNotShareACounterBetweenRoutes(t *testing.T) {
	a := apptest.New(t,
		apptest.WithEnv(appEnv()),
		apptest.WithProviders(cacheProvider()),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/search",
				Middleware(PerIP(30, time.Minute)),
				func(c app.Context) error { return c.JSON(app.M{"ok": true}) })
			a.Router().Get("/signin",
				Middleware(PerIP(2, time.Minute)),
				func(c app.Context) error { return c.JSON(app.M{"ok": true}) })
		}),
	)

	for i := 0; i < 6; i++ {
		a.Get("/search").Send().AssertStatus(http.StatusOK)
	}
	// Six searches used to leave /signin with nothing.
	a.Get("/signin").Send().AssertStatus(http.StatusOK)
	a.Get("/signin").Send().AssertStatus(http.StatusOK)
	a.Get("/signin").Send().AssertStatus(http.StatusTooManyRequests)
}

// A limit on a parameterised route counts the action, not the target.
//
// Keying on the request path would give /things/a/vote and /things/b/vote
// separate counters, which is a limit an abuser steps around by picking a
// different target — the one thing a vote limit exists to stop.
func TestAParameterisedRouteIsOneCounter(t *testing.T) {
	a := apptest.New(t,
		apptest.WithEnv(appEnv()),
		apptest.WithProviders(cacheProvider()),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/things/{id}/vote",
				Middleware(PerUser(2, time.Hour)),
				func(c app.Context) error { return c.JSON(app.M{"ok": true}) })
		}),
	)

	a.Get("/things/one/vote").Send().AssertStatus(http.StatusOK)
	a.Get("/things/two/vote").Send().AssertStatus(http.StatusOK)
	a.Get("/things/three/vote").Send().AssertStatus(http.StatusTooManyRequests)
}

// Route prefers the matched pattern, and falls back to the path for a handler
// reached without the mux — a direct mount, or a test driving a handler.
func TestRouteFallsBackToThePathWithoutAPattern(t *testing.T) {
	request, err := http.NewRequest(http.MethodPost, "http://example.test/a/b", nil)
	if err != nil {
		t.Fatal(err)
	}
	c := app.NewContext(nil, httptest.NewRecorder(), request)
	if got := Route(c); got != "POST /a/b" {
		t.Errorf("Route() = %q, want the method and path", got)
	}

	request.Pattern = "POST /a/{id}"
	if got := Route(c); got != "POST /a/{id}" {
		t.Errorf("Route() = %q, want the matched pattern", got)
	}
}

// Behind trusted proxies the client is the first address from the right of
// X-Forwarded-For that isn't a proxy: what a client writes into the header
// itself sits to its left and is never read. Behind Cloudflare and an
// ingress, every request read as the ingress, so every per-IP limit was one
// limit shared by everybody.
func TestClientIPReadsPastTrustedProxies(t *testing.T) {
	t.Cleanup(func() { trustedNetworks = nil })
	if err := TrustProxies(append(PrivateNetworks, CloudflareNetworks...)...); err != nil {
		t.Fatal(err)
	}
	if err := TrustProxies("not-a-network"); err == nil {
		t.Error("a malformed network was accepted")
	}
	if err := TrustProxies(append(PrivateNetworks, CloudflareNetworks...)...); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, peer, forwarded, want string
	}{
		{"through Cloudflare and the ingress", "10.0.0.2:443", "203.0.113.7, 172.70.1.1", "203.0.113.7"},
		{"a client writing its own header", "10.0.0.2:443", "1.2.3.4, 203.0.113.7, 172.70.1.1", "203.0.113.7"},
		{"straight to the ingress", "10.0.0.2:443", "198.51.100.9", "198.51.100.9"},
		{"not from a proxy at all", "198.51.100.9:5000", "1.2.3.4", "198.51.100.9"},
		{"a hop that isn't an address", "10.0.0.2:443", "evil, 172.70.1.1", "10.0.0.2"},
		{"no header", "10.0.0.2:443", "", "10.0.0.2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tc.peer
			if tc.forwarded != "" {
				r.Header.Set("X-Forwarded-For", tc.forwarded)
			}
			if got := forwardedClient(r, trustedNetworks); got != tc.want {
				t.Errorf("client = %s, want %s", got, tc.want)
			}
		})
	}
}

// ClientIPFromRequest is what a hook holding only an *http.Request calls — the
// oauth2 provider's, say. It must answer exactly as ClientIP does in every
// trust mode, or a limit keyed one way is bypassed the other.
func TestClientIPFromRequestAgreesWithClientIP(t *testing.T) {
	t.Cleanup(func() {
		TrustProxy(false)
		trustedNetworks = nil
	})
	trustNothing := func() { TrustProxy(false); trustedNetworks = nil }
	trustHeaders := func() { trustedNetworks = nil; TrustProxy(true) }
	trustNetworks := func() {
		TrustProxy(false)
		if err := TrustProxies(append(PrivateNetworks, CloudflareNetworks...)...); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name    string
		trust   func()
		peer    string
		headers map[string]string
		want    string
	}{
		{"no proxy trusted ignores X-Forwarded-For", trustNothing, "198.51.100.9:5000",
			map[string]string{"X-Forwarded-For": "1.2.3.4"}, "198.51.100.9"},
		{"no proxy trusted ignores CF-Connecting-IP", trustNothing, "198.51.100.9:5000",
			map[string]string{"CF-Connecting-IP": "1.2.3.4"}, "198.51.100.9"},
		{"TrustProxy reads the left-most X-Forwarded-For", trustHeaders, "10.0.0.2:443",
			map[string]string{"X-Forwarded-For": "203.0.113.7, 10.0.0.1"}, "203.0.113.7"},
		{"TrustProxy falls back to X-Real-IP", trustHeaders, "10.0.0.2:443",
			map[string]string{"X-Real-IP": " 203.0.113.8 "}, "203.0.113.8"},
		{"through Cloudflare and the ingress", trustNetworks, "10.0.0.2:443",
			map[string]string{"X-Forwarded-For": "203.0.113.7, 172.70.1.1", "CF-Connecting-IP": "203.0.113.7"}, "203.0.113.7"},
		{"a client writing its own header behind Cloudflare", trustNetworks, "10.0.0.2:443",
			map[string]string{"X-Forwarded-For": "1.2.3.4, 203.0.113.7, 172.70.1.1", "CF-Connecting-IP": "1.2.3.4"}, "203.0.113.7"},
		{"an untrusted peer's headers are ignored", trustNetworks, "198.51.100.9:5000",
			map[string]string{"X-Forwarded-For": "1.2.3.4", "CF-Connecting-IP": "1.2.3.4"}, "198.51.100.9"},
		{"a peer without a port", trustNothing, "198.51.100.10", nil, "198.51.100.10"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.trust()
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tc.peer
			for name, value := range tc.headers {
				r.Header.Set(name, value)
			}
			fromRequest := ClientIPFromRequest(r)
			fromContext := ClientIP(app.NewContext(nil, httptest.NewRecorder(), r))
			if fromRequest != tc.want {
				t.Errorf("ClientIPFromRequest = %s, want %s", fromRequest, tc.want)
			}
			if fromContext != fromRequest {
				t.Errorf("ClientIP = %s but ClientIPFromRequest = %s", fromContext, fromRequest)
			}
		})
	}
}

// The window is the App's clock's, so a test travels past it instead of
// sleeping through it.
func TestTheWindowRollsWithTheAppsClock(t *testing.T) {
	a := boot(t, &Opts{Limit: 1, Window: time.Hour, Key: func(app.Context) string {
		return "clocked-" + t.Name()
	}})
	a.FreezeTime(time.Date(2000, 1, 1, 9, 30, 0, 0, time.UTC))

	a.Get("/limited").Send().AssertStatus(http.StatusOK)
	a.Get("/limited").Send().AssertStatus(http.StatusTooManyRequests).AssertHeader("Retry-After", "1800")

	a.Travel(time.Hour)
	a.Get("/limited").Send().AssertStatus(http.StatusOK)
}
