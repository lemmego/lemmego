package oauth2

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
)

func locationQuery(t *testing.T, location string) url.Values {
	t.Helper()
	parsed, err := url.Parse(location)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Query()
}

// RFC 9207: every authorization response names its issuer, so a client
// using several authorization servers can refuse a response from the wrong
// one before sending its code anywhere.
func TestAuthorizationResponsesCarryTheIssuer(t *testing.T) {
	h := newHarness(t)
	h.server.issuerResolver = hostIssuers
	client := h.publicClient("browser", GrantAuthorizationCode)
	onA := issuerContext(t, "https://a.example.test")

	var shown ConsentData
	p := &Provider{server: h.server, ConsentView: func(_ io.Writer, data ConsentData) error { shown = data; return nil }}

	for _, decision := range []string{"approve", "deny"} {
		session := newTestSession(nil)
		get, _ := newOAuthWebContext(http.MethodGet, "/oauth/authorize?"+authorizeParams(client, "read").Encode(), nil, session)
		get.SetRequest(get.Request().WithContext(WithIssuer(get.RequestContext(), "https://a.example.test")))
		get.Set(ownerKey, "user-1")
		if err := p.showConsent(get); err != nil {
			t.Fatal(err)
		}
		post, response := newOAuthWebContext(http.MethodPost, "/oauth/authorize",
			url.Values{"_oauth_nonce": {shown.Nonce}, "decision": {decision}}, session)
		post.SetRequest(post.Request().WithContext(WithIssuer(post.RequestContext(), "https://a.example.test")))
		post.Set(ownerKey, "user-1")
		if err := p.decideConsent(post); err != nil {
			t.Fatal(err)
		}
		query := locationQuery(t, response.Header().Get("Location"))
		if got := query.Get("iss"); got != "https://a.example.test" {
			t.Errorf("%s: iss = %q, want the request's issuer; location = %s", decision, got, response.Header().Get("Location"))
		}
	}

	// An error discovered after the redirect URI is trusted goes back to the
	// client, and carries iss too.
	params := authorizeParams(client, "read")
	params.Set("response_type", "token")
	_, err := h.server.ParseAuthorizeRequest(onA, params)
	var redirect *RedirectError
	if !errors.As(err, &redirect) {
		t.Fatalf("an unsupported response_type = %v, want a redirect", err)
	}
	if got := locationQuery(t, redirect.Location()).Get("iss"); got != "https://a.example.test" {
		t.Errorf("error redirect iss = %q", got)
	}

	if !h.server.MetadataFor(onA).AuthorizationResponseIssParameterSupported {
		t.Error("the metadata does not advertise authorization_response_iss_parameter_supported")
	}
}

// The skip-consent path for a first-party client redirects without the
// consent screen, and must carry iss all the same.
func TestAFirstPartyRedirectCarriesTheIssuer(t *testing.T) {
	h := newHarness(t)
	client := h.publicClient("first", GrantAuthorizationCode)
	client.FirstParty = true
	if err := h.store.UpdateClient(ctxOf(t), client); err != nil {
		t.Fatal(err)
	}
	p := &Provider{server: h.server}
	get, response := newOAuthWebContext(http.MethodGet, "/oauth/authorize?"+authorizeParams(client, "read").Encode(), nil, newTestSession(nil))
	get.Set(ownerKey, "user-1")
	if err := p.showConsent(get); err != nil {
		t.Fatal(err)
	}
	if got := locationQuery(t, response.Header().Get("Location")).Get("iss"); got != "https://auth.example.com" {
		t.Errorf("iss = %q, want the configured issuer", got)
	}
}

func TestDefaultScopesApplyWhenNoneAreRequested(t *testing.T) {
	h := newHarness(t, func(cfg *Config) { cfg.DefaultScopes = []string{"read", "orders"} })
	client := h.publicClient("app", GrantAuthorizationCode)

	request, err := h.server.ParseAuthorizeRequest(ctxOf(t), authorizeParams(client, ""))
	if err != nil {
		t.Fatal(err)
	}
	if !request.Scopes.Equal(Scopes{"orders", "read"}) {
		t.Errorf("scopes with none requested = %v, want the defaults", request.Scopes)
	}

	// Asking for something is asking for exactly that.
	request, err = h.server.ParseAuthorizeRequest(ctxOf(t), authorizeParams(client, "write"))
	if err != nil {
		t.Fatal(err)
	}
	if !request.Scopes.Equal(Scopes{"write"}) {
		t.Errorf("scopes with write requested = %v", request.Scopes)
	}

	// A client limited to some scopes gets the defaults it may hold.
	limited := h.publicClient("limited", GrantAuthorizationCode)
	limited.Scopes = Scopes{"read", "write"}
	if err := h.store.UpdateClient(ctxOf(t), limited); err != nil {
		t.Fatal(err)
	}
	request, err = h.server.ParseAuthorizeRequest(ctxOf(t), authorizeParams(limited, ""))
	if err != nil {
		t.Fatal(err)
	}
	if !request.Scopes.Equal(Scopes{"read"}) {
		t.Errorf("a limited client's default scopes = %v, want [read]", request.Scopes)
	}

	// Without DefaultScopes nothing changes: no scope means the client's own.
	plain := newHarness(t)
	client = plain.publicClient("app", GrantAuthorizationCode)
	request, err = plain.server.ParseAuthorizeRequest(ctxOf(t), authorizeParams(client, ""))
	if err != nil {
		t.Fatal(err)
	}
	if len(request.Scopes) != 0 {
		t.Errorf("scopes without DefaultScopes = %v, want none", request.Scopes)
	}
}

func TestDisablingTheDeviceFlowUnmountsIt(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		keysDir := t.TempDir()
		if err := WriteKey(keysDir, sharedTestKey(t)); err != nil {
			t.Fatal(err)
		}
		cfg := defaultConfig()
		cfg.Issuer = "https://auth.example.test"
		cfg.KeysPath = keysDir
		cfg.DisableDeviceFlow = disabled
		provider := &Provider{Configure: use(cfg), Store: NewMemoryStore()}
		engine := app.Configure(
			app.WithEnv(map[string]string{"APP_NAME": "oauth-test", "APP_ENV": "test"}),
			app.WithProviders([]app.Provider{provider}),
		)
		if err := engine.Boot(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
		handler := engine.Handler()

		var mounted []string
		for _, route := range engine.Router().Routes() {
			mounted = append(mounted, route.Method+" "+route.Path)
		}
		hasDevicePage := slices.Contains(mounted, "GET /oauth/device")

		request := httptest.NewRequest(http.MethodPost, "/oauth/device/code", nil)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		deviceCodeMissing := recorder.Code == http.StatusNotFound

		document := provider.Server().MetadataFor(ctxOf(t))
		advertised := document.DeviceAuthorizationEndpoint != "" ||
			slices.Contains(document.GrantTypesSupported, GrantDeviceCode)

		if hasDevicePage == disabled || deviceCodeMissing != disabled || advertised == disabled {
			t.Errorf("DisableDeviceFlow=%v: device page mounted=%v, /device/code status=%d, advertised=%v",
				disabled, hasDevicePage, recorder.Code, advertised)
		}
	}
}

func TestConfigurationReadsTheMCPSettings(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"OAUTH_ISSUER":                         "https://auth.example.test",
		"OAUTH_LOOPBACK_LOCALHOST":             "true",
		"OAUTH_DEVICE_FLOW":                    "false",
		"OAUTH_DEFAULT_SCOPES":                 "mcp:read, mcp:write",
		"OAUTH_REGISTRATION_ENABLED":           "true",
		"OAUTH_REGISTRATION_LIMIT":             "7",
		"OAUTH_REGISTRATION_WINDOW":            "30m",
		"OAUTH_REGISTRATION_UNUSED_CLIENT_TTL": "48h",
	})
	cfg := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if !cfg.LoopbackLocalhost || !cfg.DisableDeviceFlow {
		t.Errorf("loopback_localhost=%v disable_device_flow=%v", cfg.LoopbackLocalhost, cfg.DisableDeviceFlow)
	}
	if !slices.Equal(cfg.DefaultScopes, []string{"mcp:read", "mcp:write"}) {
		t.Errorf("default_scopes = %v", cfg.DefaultScopes)
	}
	r := cfg.Registration
	if !r.Enabled || r.Limit != 7 || r.Window != 30*time.Minute || r.UnusedClientTTL != 48*time.Hour || r.MaxRedirectURIs != 5 {
		t.Errorf("registration = %+v", r)
	}

	defaults := ConfigFromEnv(config.MapEnv(nil))
	if defaults.LoopbackLocalhost || defaults.DisableDeviceFlow || defaults.Registration.Enabled || len(defaults.DefaultScopes) != 0 {
		t.Errorf("defaults changed behaviour: %+v", defaults)
	}
}
