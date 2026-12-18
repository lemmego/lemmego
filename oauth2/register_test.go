package oauth2

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/ratelimit"
)

func registrationHarness(t *testing.T, configure ...func(*Config)) *harness {
	t.Helper()
	return newHarness(t, append([]func(*Config){func(cfg *Config) {
		cfg.Registration.Enabled = true
	}}, configure...)...)
}

// register posts a registration document from an address.
func (h *harness) register(body any, remoteAddr string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.registerOn(h.server.HandleRegister, body, remoteAddr, "")
}

func (h *harness) registerOn(handler http.HandlerFunc, body any, remoteAddr, host string) *httptest.ResponseRecorder {
	h.t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		h.t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(string(encoded)))
	request.Header.Set("Content-Type", "application/json")
	if remoteAddr != "" {
		request.RemoteAddr = remoteAddr
	}
	if host != "" {
		request.Host = host
	}
	recorder := httptest.NewRecorder()
	handler(recorder, request)
	return recorder
}

func registrationError(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()
	if recorder.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400; body = %s", recorder.Code, recorder.Body)
	}
	code, _ := decodeBody(t, recorder)["error"].(string)
	return code
}

func TestRegistrationRegistersAPublicClient(t *testing.T) {
	h := registrationHarness(t)
	longName := strings.Repeat("é", 150)

	recorder := h.register(map[string]any{
		"redirect_uris": []string{"https://claude.example/cb", "http://127.0.0.1/cb"},
		"client_name":   "  Claude‮\x07 " + longName,
		"logo_uri":      "https://evil.example/logo.png",
		"client_uri":    "https://evil.example",
		"tos_uri":       "https://evil.example/tos",
		"scope":         "read write",
	}, "")

	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body)
	}
	if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	body := decodeBody(t, recorder)
	for _, ignored := range []string{"logo_uri", "client_uri", "tos_uri", "client_secret"} {
		if _, ok := body[ignored]; ok {
			t.Errorf("the response carries %s: %v", ignored, body)
		}
	}
	if body["token_endpoint_auth_method"] != "none" || body["scope"] != "read write" {
		t.Errorf("accepted metadata = %v", body)
	}
	if grants, _ := json.Marshal(body["grant_types"]); string(grants) != `["authorization_code","refresh_token"]` {
		t.Errorf("grant_types = %s", grants)
	}
	if types, _ := json.Marshal(body["response_types"]); string(types) != `["code"]` {
		t.Errorf("response_types = %s", types)
	}
	if issuedAt, _ := body["client_id_issued_at"].(float64); int64(issuedAt) != h.clock.Now().Unix() {
		t.Errorf("client_id_issued_at = %v", body["client_id_issued_at"])
	}

	clientID, _ := body["client_id"].(string)
	client, err := h.store.Client(ctxOf(t), clientID)
	if err != nil {
		t.Fatalf("the client was not stored: %v", err)
	}
	if !client.Dynamic || client.Confidential || client.Issuer != "https://auth.example.com" {
		t.Errorf("stored client = %+v", client)
	}
	if strings.ContainsAny(client.Name, "‮\x07") || !strings.HasPrefix(client.Name, "Claude ") {
		t.Errorf("client name was not sanitised: %q", client.Name)
	}
	if n := len([]rune(client.Name)); n > 100 {
		t.Errorf("client name is %d runes, want at most 100", n)
	}
	if body["client_name"] != client.Name {
		t.Errorf("echoed client_name %q differs from the stored %q", body["client_name"], client.Name)
	}

	// And it works: a public client completing the flow with PKCE.
	params := authorizeParams(client, "read")
	params.Set("redirect_uri", "https://claude.example/cb")
	request, err := h.server.ParseAuthorizeRequest(ctxOf(t), params)
	if err != nil {
		t.Fatal(err)
	}
	code, err := h.server.GrantAuthorization(ctxOf(t), request, "user-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.server.Token(ctxOf(t), "", url.Values{
		"grant_type": {GrantAuthorizationCode}, "client_id": {client.ID}, "code": {code},
		"redirect_uri": {"https://claude.example/cb"}, "code_verifier": {testVerifier},
	}); err != nil {
		t.Errorf("a registered client could not complete the flow: %v", err)
	}
}

func TestRegistrationRefusesUnsafeRedirectURIs(t *testing.T) {
	h := registrationHarness(t)
	for name, uris := range map[string][]string{
		"none":                nil,
		"http off loopback":   {"http://claude.example/cb"},
		"a fragment":          {"https://claude.example/cb#x"},
		"userinfo":            {"https://claude.example@evil.example/cb"},
		"relative":            {"/cb"},
		"more than the limit": {"https://a.example/1", "https://a.example/2", "https://a.example/3", "https://a.example/4", "https://a.example/5", "https://a.example/6"},
		"one bad among good":  {"https://claude.example/cb", "http://evil.example/cb"},
	} {
		recorder := h.register(map[string]any{"redirect_uris": uris}, "")
		if code := registrationError(t, recorder); code != ErrCodeInvalidRedirectURI {
			t.Errorf("%s: error = %q, want invalid_redirect_uri", name, code)
		}
	}
}

func TestRegistrationRefusesMetadataItDoesNotSupport(t *testing.T) {
	h := registrationHarness(t)
	for name, document := range map[string]map[string]any{
		"a confidential client": {"token_endpoint_auth_method": "client_secret_basic"},
		"an unknown auth":       {"token_endpoint_auth_method": "private_key_jwt"},
		"client credentials":    {"grant_types": []string{"client_credentials"}},
		"refresh alone":         {"grant_types": []string{"refresh_token"}},
		"the device grant":      {"grant_types": []string{GrantAuthorizationCode, GrantDeviceCode}},
		"the implicit response": {"response_types": []string{"token"}},
		"an unknown scope":      {"scope": "read billing"},
		"the wildcard":          {"scope": "*"},
	} {
		document["redirect_uris"] = []string{"https://claude.example/cb"}
		if code := registrationError(t, h.register(document, "")); code != ErrCodeInvalidClientMetadata {
			t.Errorf("%s: error = %q, want invalid_client_metadata", name, code)
		}
	}
}

func TestRegistrationIssuesASecretOnlyWhenAllowed(t *testing.T) {
	h := registrationHarness(t, func(cfg *Config) { cfg.Registration.AllowConfidential = true })
	recorder := h.register(map[string]any{
		"redirect_uris":              []string{"https://claude.example/cb"},
		"token_endpoint_auth_method": "client_secret_post",
	}, "")
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body)
	}
	body := decodeBody(t, recorder)
	secret, _ := body["client_secret"].(string)
	if secret == "" || body["client_secret_expires_at"] != float64(0) {
		t.Fatalf("response = %v, want a secret that does not expire", body)
	}
	client, err := h.store.Client(ctxOf(t), body["client_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if !client.Confidential || client.SecretHash != HashSecret(secret) {
		t.Errorf("stored client = %+v", client)
	}
}

func TestRegistrationIsRateLimitedPerAddress(t *testing.T) {
	h := registrationHarness(t, func(cfg *Config) { cfg.Registration.Limit = 2 })
	document := map[string]any{"redirect_uris": []string{"https://claude.example/cb"}}

	for i := 0; i < 2; i++ {
		if got := h.register(document, "203.0.113.7:4000").Code; got != http.StatusCreated {
			t.Fatalf("registration %d = %d", i+1, got)
		}
	}
	limited := h.register(document, "203.0.113.7:4001")
	if limited.Code != http.StatusTooManyRequests {
		t.Fatalf("third registration = %d, want 429", limited.Code)
	}
	if limited.Header().Get("Retry-After") == "" {
		t.Error("a 429 without Retry-After")
	}
	if got := h.register(document, "198.51.100.1:4000").Code; got != http.StatusCreated {
		t.Errorf("another address = %d, want 201", got)
	}

	// Behind a proxy every caller shares its address; the hook is how the
	// application says where the real one is.
	h.server.clientIP = func(r *http.Request) string { return r.Header.Get("X-Test-Client") }
	request := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{"redirect_uris":["https://claude.example/cb"]}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Test-Client", "192.0.2.50")
	request.RemoteAddr = "203.0.113.7:4002"
	recorder := httptest.NewRecorder()
	h.server.HandleRegister(recorder, request)
	if recorder.Code != http.StatusCreated {
		t.Errorf("a caller the hook distinguishes = %d, want 201", recorder.Code)
	}
}

// With no hook, the registration limit reads the caller the way the
// application's own rate limits do: behind proxies trusted with
// ratelimit.TrustProxies, each forwarded client is its own caller rather than
// every caller sharing the proxy's address.
func TestRegistrationReadsTheClientIPAsRatelimitDoes(t *testing.T) {
	if err := ratelimit.TrustProxies(ratelimit.PrivateNetworks...); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ratelimit.TrustProxies() })

	h := registrationHarness(t, func(cfg *Config) { cfg.Registration.Limit = 1 })
	from := func(client string) int {
		request := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{"redirect_uris":["https://claude.example/cb"]}`))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Forwarded-For", client)
		request.RemoteAddr = "10.0.0.2:443"
		recorder := httptest.NewRecorder()
		h.server.HandleRegister(recorder, request)
		return recorder.Code
	}

	if got := from("203.0.113.7"); got != http.StatusCreated {
		t.Fatalf("first caller = %d, want 201", got)
	}
	if got := from("198.51.100.1"); got != http.StatusCreated {
		t.Errorf("a second caller behind the same proxy = %d, want 201: the limit counted the proxy", got)
	}
	if got := from("203.0.113.7"); got != http.StatusTooManyRequests {
		t.Errorf("the first caller again = %d, want 429", got)
	}
}

// A client registered on one tenant's host must not exist on another's,
// or one tenant's registrations would be usable to phish another's users.
func TestAClientFromOneIssuerIsUnknownOnAnother(t *testing.T) {
	h := registrationHarness(t, func(cfg *Config) { cfg.Registration.AllowConfidential = true })
	h.server.issuerResolver = hostIssuers
	handler := h.server.bindIssuer(http.HandlerFunc(h.server.HandleRegister)).ServeHTTP

	recorder := h.registerOn(handler, map[string]any{
		"redirect_uris":              []string{"https://app.example.com/cb"},
		"token_endpoint_auth_method": "client_secret_basic",
	}, "", "a.example.test")
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body)
	}
	body := decodeBody(t, recorder)
	client, err := h.store.Client(ctxOf(t), body["client_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if client.Issuer != "https://a.example.test" {
		t.Fatalf("the client is bound to %q", client.Issuer)
	}
	secret := body["client_secret"].(string)

	onA, onB := issuerContext(t, "https://a.example.test"), issuerContext(t, "https://b.example.test")

	if _, err := h.server.ParseAuthorizeRequest(onB, authorizeParams(client, "read")); oauthErrorCode(err) != ErrCodeInvalidClient {
		t.Errorf("authorize on another issuer = %v, want invalid_client rendered, not redirected", err)
	}
	request, err := h.server.ParseAuthorizeRequest(onA, authorizeParams(client, "read"))
	if err != nil {
		t.Fatalf("authorize on its own issuer = %v", err)
	}
	code, err := h.server.GrantAuthorization(onA, request, "user-1", nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := h.server.Token(onB, "", exchangeParams(client, secret, code)); oauthErrorCode(err) != ErrCodeInvalidClient {
		t.Errorf("token on another issuer = %v, want invalid_client", err)
	}
	if _, err := h.server.Token(onA, "", exchangeParams(client, secret, code)); err != nil {
		t.Errorf("token on its own issuer = %v", err)
	}
}

func TestPruneRemovesUnusedDynamicClientsAndKeepsUsedOnes(t *testing.T) {
	h := registrationHarness(t)
	register := func() *Client {
		recorder := h.register(map[string]any{"redirect_uris": []string{"https://app.example.com/cb"}}, "")
		if recorder.Code != http.StatusCreated {
			t.Fatalf("status = %d", recorder.Code)
		}
		client, err := h.store.Client(ctxOf(t), decodeBody(t, recorder)["client_id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		return client
	}
	unused, used := register(), register()
	h.authorizeFor(used, "")
	static := h.publicClient("static", GrantAuthorizationCode)

	// Inside the TTL nothing goes, used or not.
	h.clock.Advance(23 * time.Hour)
	result, err := h.server.Prune(ctxOf(t), h.clock.Now().Add(-168*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if result.DynamicClients != 0 {
		t.Errorf("pruned %d clients inside the TTL", result.DynamicClients)
	}

	h.clock.Advance(2 * time.Hour)
	result, err = h.server.Prune(ctxOf(t), h.clock.Now().Add(-168*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if result.DynamicClients != 1 {
		t.Errorf("pruned %d dynamic clients, want 1", result.DynamicClients)
	}
	if _, err := h.store.Client(ctxOf(t), unused.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("the unused dynamic client survived: %v", err)
	}
	for _, kept := range []*Client{used, static} {
		if _, err := h.store.Client(ctxOf(t), kept.ID); err != nil {
			t.Errorf("%s was pruned: %v", kept.ID, err)
		}
	}
}

func TestRegistrationIsMountedAndAdvertisedOnlyWhenEnabled(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		keysDir := t.TempDir()
		if err := WriteKey(keysDir, sharedTestKey(t)); err != nil {
			t.Fatal(err)
		}
		cfg := defaultConfig()
		cfg.Issuer = "https://auth.example.test"
		cfg.KeysPath = keysDir
		cfg.Registration.Enabled = enabled
		provider := &Provider{Configure: use(cfg), Store: NewMemoryStore()}
		engine := app.Configure(
			app.WithConfig(config.M{"app": config.M{"name": "oauth-test", "env": "test", "port": 0}}),
			app.WithProviders([]app.Provider{provider}),
		)
		if err := engine.Boot(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
		handler := engine.Handler()

		request := httptest.NewRequest(http.MethodPost, "/oauth/register",
			strings.NewReader(`{"redirect_uris":["https://claude.example/cb"]}`))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)

		want := http.StatusNotFound
		if enabled {
			want = http.StatusCreated
		}
		if recorder.Code != want {
			t.Errorf("enabled=%v: POST /oauth/register = %d, want %d", enabled, recorder.Code, want)
		}

		document := provider.Server().MetadataFor(ctxOf(t))
		if advertised := document.RegistrationEndpoint != ""; advertised != enabled {
			t.Errorf("enabled=%v: registration_endpoint = %q", enabled, document.RegistrationEndpoint)
		}
		if enabled && document.RegistrationEndpoint != "https://auth.example.test/oauth/register" {
			t.Errorf("registration_endpoint = %q", document.RegistrationEndpoint)
		}
	}
}
