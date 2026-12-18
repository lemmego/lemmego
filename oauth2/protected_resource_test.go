package oauth2

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"lemmego.org/app"
)

const prmURL = "https://auth.example.com/.well-known/oauth-protected-resource/mcp"

// signedToken writes a token row and signs it, for a resource server test.
func (h *harness) signedToken(id, audience string, scopes ...string) string {
	h.t.Helper()
	access := &AccessToken{
		ID: id, UserID: "42", ClientID: "app", Scopes: newScopes(scopes),
		FamilyID: "fam-" + id, Audience: audience,
		ExpiresAt: h.clock.Now().Add(time.Hour), CreatedAt: h.clock.Now(),
	}
	if err := h.store.CreateAccessToken(ctxOf(h.t), access); err != nil {
		h.t.Fatal(err)
	}
	signed, err := h.server.signAccessToken(ctxOf(h.t), access)
	if err != nil {
		h.t.Fatal(err)
	}
	return signed
}

func protectRequest(header string) (app.Context, *httptest.ResponseRecorder) {
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	if header != "" {
		req.Header.Set("Authorization", header)
	}
	rec := httptest.NewRecorder()
	return app.NewContext(nil, rec, req), rec
}

func mcpOptions() ProtectOptions {
	return ProtectOptions{
		Scopes:           []string{"read", "write"},
		Audience:         func(app.Context) string { return "https://auth.example.com/mcp" },
		ResourceMetadata: func(app.Context) string { return prmURL },
	}
}

func TestProtectWithChallengesAMissingTokenWithResourceMetadata(t *testing.T) {
	h := newHarness(t)
	p := &Provider{server: h.server}

	c, rec := protectRequest("")
	if err := p.ProtectWith(mcpOptions())(c); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	want := `Bearer realm="api", resource_metadata="` + prmURL + `", scope="read write"`
	if got := rec.Header().Get("WWW-Authenticate"); got != want {
		t.Errorf("challenge =\n %s\nwant\n %s", got, want)
	}
	var body map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["error"] != "unauthorized" || body["error_description"] != "an access token is required" {
		t.Errorf("body = %v", body)
	}
}

func TestProtectWithChallengesATokenForAnotherAudienceAsInvalid(t *testing.T) {
	h := newHarness(t)
	p := &Provider{server: h.server}
	// A valid token, but for the default audience rather than the MCP
	// endpoint, so VerifyFor must refuse it.
	signed := h.signedToken("jti-aud", "", "read", "write")

	c, rec := protectRequest("Bearer " + signed)
	if err := p.ProtectWith(mcpOptions())(c); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	want := `Bearer realm="api", error="invalid_token", error_description="the access token is invalid or has expired", resource_metadata="` + prmURL + `"`
	if got := rec.Header().Get("WWW-Authenticate"); got != want {
		t.Errorf("challenge =\n %s\nwant\n %s", got, want)
	}

	// The same token is accepted where the default audience is expected.
	c, rec = protectRequest("Bearer " + signed)
	if err := p.Protect("read")(c); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK {
		t.Errorf("default-audience Protect status = %d, want 200", rec.Code)
	}
}

func TestProtectWithAcceptsATokenForItsAudience(t *testing.T) {
	h := newHarness(t)
	p := &Provider{server: h.server}
	signed := h.signedToken("jti-mcp", "https://auth.example.com/mcp", "read", "write")

	c, rec := protectRequest("Bearer " + signed)
	if err := p.ProtectWith(mcpOptions())(c); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || rec.Header().Get("WWW-Authenticate") != "" {
		t.Fatalf("status = %d challenge = %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}
	principal, ok := PrincipalFrom(c)
	if !ok || principal.Audience != "https://auth.example.com/mcp" {
		t.Errorf("principal = %#v", principal)
	}
}

func TestProtectWithChallengesInsufficientScopeWith403(t *testing.T) {
	h := newHarness(t)
	p := &Provider{server: h.server}
	signed := h.signedToken("jti-scope", "https://auth.example.com/mcp", "read")

	c, rec := protectRequest("Bearer " + signed)
	if err := p.ProtectWith(mcpOptions())(c); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	want := `Bearer realm="api", error="insufficient_scope", error_description="this token does not grant read write", resource_metadata="` + prmURL + `", scope="read write"`
	if got := rec.Header().Get("WWW-Authenticate"); got != want {
		t.Errorf("challenge =\n %s\nwant\n %s", got, want)
	}
	var body map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["error"] != "insufficient_scope" || body["scope"] != "read write" {
		t.Errorf("body = %v", body)
	}
}

// Protect keeps its old shape: realm "api", and no resource_metadata when
// none was configured.
func TestProtectChallengesWithoutResourceMetadata(t *testing.T) {
	h := newHarness(t)
	p := &Provider{server: h.server}

	c, rec := protectRequest("Bearer not-a-jwt")
	if err := p.Protect("read")(c); err != nil {
		t.Fatal(err)
	}
	want := `Bearer realm="api", error="invalid_token", error_description="the access token is invalid or has expired"`
	if got := rec.Header().Get("WWW-Authenticate"); rec.Code != http.StatusUnauthorized || got != want {
		t.Errorf("status = %d challenge = %q, want %q", rec.Code, got, want)
	}
}

func TestBearerChallengeEscapesQuotesAndBackslashes(t *testing.T) {
	got := bearerChallenge("realm", `a"b\c`, "error", "", "scope", "x\r\ny")
	want := `Bearer realm="a\"b\\c", scope="x  y"`
	if got != want {
		t.Errorf("challenge = %s, want %s", got, want)
	}

	h := newHarness(t)
	p := &Provider{server: h.server}
	c, rec := protectRequest("")
	options := mcpOptions()
	options.Realm = `say "hi"`
	if err := p.ProtectWith(options)(c); err != nil {
		t.Fatal(err)
	}
	if got := rec.Header().Get("WWW-Authenticate"); got != `Bearer realm="say \"hi\"", resource_metadata="`+prmURL+`", scope="read write"` {
		t.Errorf("challenge = %s", got)
	}
}

func TestProtectedResourceMetadataURL(t *testing.T) {
	for _, c := range []struct{ resource, want string }{
		{"https://h.example/mcp", "https://h.example/.well-known/oauth-protected-resource/mcp"},
		{"https://h.example", "https://h.example/.well-known/oauth-protected-resource"},
		{"https://h.example/", "https://h.example/.well-known/oauth-protected-resource"},
		{"https://h.example:8443/a/b", "https://h.example:8443/.well-known/oauth-protected-resource/a/b"},
		{"https://h.example/mcp?x=1", "https://h.example/.well-known/oauth-protected-resource/mcp?x=1"},
		{"/mcp", ""},
		{"not a url", ""},
	} {
		if got := ProtectedResourceMetadataURL(c.resource); got != c.want {
			t.Errorf("ProtectedResourceMetadataURL(%q) = %q, want %q", c.resource, got, c.want)
		}
	}
}

func TestProtectedResourceHandler(t *testing.T) {
	h := newHarness(t)
	p := &Provider{server: h.server}
	handler := p.ProtectedResourceHandler(func(r *http.Request) (*ProtectedResource, bool) {
		if r.Host != "auth.example.com" {
			// false alone decides; the document is not served.
			return &ProtectedResource{Resource: "https://" + r.Host}, false
		}
		return &ProtectedResource{
			Resource:               "https://auth.example.com/mcp",
			AuthorizationServers:   []string{"https://auth.example.com"},
			ScopesSupported:        []string{"read"},
			BearerMethodsSupported: []string{"header"},
		}, true
	})

	req := httptest.NewRequest(http.MethodGet, "https://auth.example.com/.well-known/oauth-protected-resource/mcp", nil)
	req.Header.Set("Origin", "https://claude.ai")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	want := `{"resource":"https://auth.example.com/mcp","authorization_servers":["https://auth.example.com"],"scopes_supported":["read"],"bearer_methods_supported":["header"]}`
	if got := rec.Body.String(); got != want {
		t.Errorf("body =\n %s\nwant\n %s", got, want)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=300" {
		t.Errorf("Cache-Control = %q", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodOptions, "https://auth.example.com/.well-known/oauth-protected-resource/mcp", nil))
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("preflight status = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://other.example.com/.well-known/oauth-protected-resource/mcp", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("undescribed host status = %d, want 404", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "https://auth.example.com/.well-known/oauth-protected-resource/mcp", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", rec.Code)
	}
}

// A host the IssuerResolver refuses has no protected resource either, and
// describe sees the resolved issuer on the request.
func TestProtectedResourceHandlerRunsUnderTheIssuer(t *testing.T) {
	h := newHarness(t)
	h.server.issuerResolver = func(r *http.Request) (string, bool) {
		if r.Host == "acme.example.com" {
			return "https://acme.example.com", true
		}
		return "", false
	}
	p := &Provider{server: h.server}
	var seen string
	handler := p.ProtectedResourceHandler(func(r *http.Request) (*ProtectedResource, bool) {
		seen, _ = IssuerFrom(r.Context())
		return &ProtectedResource{Resource: seen + "/mcp", AuthorizationServers: []string{seen}}, true
	})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://acme.example.com/.well-known/oauth-protected-resource/mcp", nil))
	if rec.Code != http.StatusOK || seen != "https://acme.example.com" {
		t.Errorf("status = %d issuer = %q", rec.Code, seen)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://stranger.example.com/.well-known/oauth-protected-resource/mcp", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("refused host status = %d, want 404", rec.Code)
	}
}
