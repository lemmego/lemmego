package oauth2

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
)

// hostIssuers serves a.example.test and b.example.test as two authorization
// servers, and nothing else.
func hostIssuers(r *http.Request) (string, bool) {
	switch r.Host {
	case "a.example.test", "b.example.test":
		return "https://" + r.Host, true
	}
	return "", false
}

func issuerContext(t *testing.T, issuer string) context.Context {
	t.Helper()
	return WithIssuer(ctxOf(t), issuer)
}

// authorizeParams is a well-formed authorization request for client.
func authorizeParams(client *Client, scope string) url.Values {
	return url.Values{
		"client_id":             {client.ID},
		"response_type":         {"code"},
		"redirect_uri":          {"https://app.example.com/cb"},
		"scope":                 {scope},
		"code_challenge":        {ChallengeFor(testVerifier)},
		"code_challenge_method": {"S256"},
		"state":                 {"xyz"},
	}
}

// exchangeParams redeems code at the token endpoint.
func exchangeParams(client *Client, secret, code string) url.Values {
	return url.Values{
		"grant_type":    {GrantAuthorizationCode},
		"client_id":     {client.ID},
		"client_secret": {secret},
		"code":          {code},
		"redirect_uri":  {"https://app.example.com/cb"},
		"code_verifier": {testVerifier},
	}
}

// One key signs for every host, so only the iss and aud checks stand between
// a token minted on one tenant and the API of another.
func TestATokenFromOneIssuerIsRefusedByAnother(t *testing.T) {
	h := newHarness(t)
	h.server.issuerResolver = hostIssuers
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)

	onA := issuerContext(t, "https://a.example.test")
	request, err := h.server.ParseAuthorizeRequest(onA, authorizeParams(client, "read"))
	if err != nil {
		t.Fatal(err)
	}
	code, err := h.server.GrantAuthorization(onA, request, "user-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := h.server.Token(onA, "", exchangeParams(client, secret, code))
	if err != nil {
		t.Fatal(err)
	}

	claims := claimsOf(t, response.AccessToken)
	if claims["iss"] != "https://a.example.test" {
		t.Errorf("iss = %v, want the issuer the request resolved to", claims["iss"])
	}
	if _, err := h.server.Verify(onA, response.AccessToken); err != nil {
		t.Errorf("Verify on the issuing host = %v", err)
	}
	if _, err := h.server.Verify(issuerContext(t, "https://b.example.test"), response.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("Verify on another host = %v, want ErrInvalidToken", err)
	}
	// The configured issuer is a third name, and must not be a way in either.
	if _, err := h.server.Verify(ctxOf(t), response.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("Verify with no issuer on the context = %v, want ErrInvalidToken", err)
	}
}

func TestMetadataNamesTheRequestsIssuer(t *testing.T) {
	h := newHarness(t)
	h.server.issuerResolver = hostIssuers
	handler := h.server.bindIssuer(http.HandlerFunc(h.server.HandleMetadata))

	for _, host := range []string{"a.example.test", "b.example.test"} {
		request := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil)
		request.Host = host
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)

		if recorder.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", host, recorder.Code)
		}
		var document Metadata
		if err := json.NewDecoder(recorder.Body).Decode(&document); err != nil {
			t.Fatal(err)
		}
		want := "https://" + host
		if document.Issuer != want {
			t.Errorf("%s: issuer = %q, want %q", host, document.Issuer, want)
		}
		if document.TokenEndpoint != want+"/oauth/token" || document.AuthorizationEndpoint != want+"/oauth/authorize" {
			t.Errorf("%s: endpoints = %q, %q", host, document.TokenEndpoint, document.AuthorizationEndpoint)
		}
		if document.JWKSURI != want+"/.well-known/jwks.json" {
			t.Errorf("%s: jwks_uri = %q", host, document.JWKSURI)
		}
	}
}

// A host the resolver refuses is not an authorization server, so nothing
// mounted there may answer as one — not the protocol endpoints, and not the
// consent screen, which would otherwise send the visitor to sign in.
func TestAnUnknownHostIsNotAnAuthorizationServer(t *testing.T) {
	keysDir := t.TempDir()
	if err := WriteKey(keysDir, sharedTestKey(t)); err != nil {
		t.Fatal(err)
	}
	provider := &Provider{
		Configure: func(cfg *Config, _ *app.ConfigContext) {
			cfg.Issuer, cfg.KeysPath = "https://fallback.example.test", keysDir
		},
		Store:  NewMemoryStore(),
		Issuer: hostIssuers,
	}
	engine := app.Configure(
		app.WithConfig(config.M{"app": config.M{"name": "oauth-test", "env": "test", "port": 0}}),
		app.WithProviders([]app.Provider{provider}),
	)
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	handler := engine.Handler()

	serve := func(method, host, target string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, target, nil)
		request.Host = host
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}

	for _, target := range []struct{ method, path string }{
		{http.MethodGet, "/.well-known/oauth-authorization-server"},
		{http.MethodGet, "/.well-known/jwks.json"},
		{http.MethodPost, "/oauth/token"},
		{http.MethodPost, "/oauth/revoke"},
		{http.MethodPost, "/oauth/introspect"},
		{http.MethodGet, "/oauth/authorize?client_id=x"},
	} {
		if got := serve(target.method, "console.example.test", target.path); got.Code != http.StatusNotFound {
			t.Errorf("%s %s on an unknown host = %d, want 404", target.method, target.path, got.Code)
		}
	}

	recorder := serve(http.MethodGet, "a.example.test", "/.well-known/oauth-authorization-server")
	if recorder.Code != http.StatusOK {
		t.Fatalf("metadata on a known host = %d", recorder.Code)
	}
	var document Metadata
	if err := json.NewDecoder(recorder.Body).Decode(&document); err != nil {
		t.Fatal(err)
	}
	if document.Issuer != "https://a.example.test" {
		t.Errorf("issuer = %q", document.Issuer)
	}
}
