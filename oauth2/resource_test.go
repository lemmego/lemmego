package oauth2

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const mcpResource = "https://auth.example.com/mcp"

// authorizeFor runs an authorization naming resource and returns the code.
func (h *harness) authorizeFor(client *Client, resource string) string {
	h.t.Helper()
	params := authorizeParams(client, "read")
	if resource != "" {
		params.Set("resource", resource)
	}
	request, err := h.server.ParseAuthorizeRequest(ctxOf(h.t), params)
	if err != nil {
		h.t.Fatalf("authorize: %v", err)
	}
	code, err := h.server.GrantAuthorization(ctxOf(h.t), request, "user-1", nil)
	if err != nil {
		h.t.Fatalf("granting: %v", err)
	}
	return code
}

func audienceOf(t *testing.T, token string) any {
	t.Helper()
	aud := claimsOf(t, token)["aud"]
	if list, ok := aud.([]any); ok && len(list) == 1 {
		return list[0]
	}
	return aud
}

func TestTheTokenIsForTheResourceAskedFor(t *testing.T) {
	h := newHarness(t)
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)

	response, err := h.server.Token(ctxOf(t), "", exchangeParams(client, secret, h.authorizeFor(client, mcpResource)))
	if err != nil {
		t.Fatal(err)
	}
	if got := audienceOf(t, response.AccessToken); got != mcpResource {
		t.Errorf("aud = %v, want %q", got, mcpResource)
	}

	principal, err := h.server.VerifyFor(ctxOf(t), response.AccessToken, mcpResource)
	if err != nil {
		t.Fatalf("VerifyFor the resource = %v", err)
	}
	if principal.Audience != mcpResource {
		t.Errorf("Principal.Audience = %q", principal.Audience)
	}

	// Another resource on the same host, and the default audience, must both
	// refuse it: that is the point of binding a token to a resource.
	if _, err := h.server.VerifyFor(ctxOf(t), response.AccessToken, "https://auth.example.com/api"); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("VerifyFor another resource = %v, want ErrInvalidToken", err)
	}
	if _, err := h.server.Verify(ctxOf(t), response.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("Verify for the default audience = %v, want ErrInvalidToken", err)
	}

	row, err := h.store.AccessToken(ctxOf(t), principal.TokenID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Audience != mcpResource {
		t.Errorf("the access token row's audience = %q", row.Audience)
	}

	// Introspection and revocation answer for every audience, or a client
	// could not revoke a token it was issued for a resource.
	introspection, err := h.server.Introspect(ctxOf(t), "", url.Values{
		"client_id": {client.ID}, "client_secret": {secret}, "token": {response.AccessToken},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !introspection.Active || introspection.Aud != mcpResource {
		t.Errorf("introspection = %+v, want active with aud %q", introspection, mcpResource)
	}
	if err := h.server.Revoke(ctxOf(t), "", url.Values{
		"client_id": {client.ID}, "client_secret": {secret}, "token": {response.AccessToken},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.server.VerifyFor(ctxOf(t), response.AccessToken, mcpResource); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("a revoked resource token still verifies: %v", err)
	}
}

func TestAMismatchedResourceAtExchangeIsInvalidTarget(t *testing.T) {
	h := newHarness(t)
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)

	params := exchangeParams(client, secret, h.authorizeFor(client, mcpResource))
	params.Set("resource", "https://auth.example.com/admin")
	_, err := h.server.Token(ctxOf(t), "", params)
	if oauthErrorCode(err) != ErrCodeInvalidTarget {
		t.Fatalf("exchange naming another resource = %v, want invalid_target", err)
	}

	// Repeating the resource the user consented to is fine.
	params = exchangeParams(client, secret, h.authorizeFor(client, mcpResource))
	params.Set("resource", mcpResource)
	if _, err := h.server.Token(ctxOf(t), "", params); err != nil {
		t.Fatalf("exchange repeating the resource = %v", err)
	}
}

func TestARefreshKeepsTheAudience(t *testing.T) {
	h := newHarness(t)
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)

	first, err := h.server.Token(ctxOf(t), "", exchangeParams(client, secret, h.authorizeFor(client, mcpResource)))
	if err != nil {
		t.Fatal(err)
	}
	refreshed, err := h.refresh(client, secret, first.RefreshToken, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := audienceOf(t, refreshed.AccessToken); got != mcpResource {
		t.Errorf("aud after refresh = %v, want %q", got, mcpResource)
	}

	_, err = h.server.Token(ctxOf(t), "", url.Values{
		"grant_type": {GrantRefreshToken}, "client_id": {client.ID}, "client_secret": {secret},
		"refresh_token": {refreshed.RefreshToken}, "resource": {"https://auth.example.com/admin"},
	})
	if oauthErrorCode(err) != ErrCodeInvalidTarget {
		t.Fatalf("refresh naming another resource = %v, want invalid_target", err)
	}
}

// Without a resource indicator nothing changes: the token carries the
// configured audience and Verify accepts it, exactly as before.
func TestWithoutAResourceTheAudienceIsTheDefault(t *testing.T) {
	h := newHarness(t)
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)

	response, err := h.exchange(client, secret, h.authorize(client, testVerifier, "read"), testVerifier)
	if err != nil {
		t.Fatal(err)
	}
	if got := audienceOf(t, response.AccessToken); got != "https://auth.example.com" {
		t.Errorf("aud = %v, want the issuer", got)
	}
	principal, err := h.server.Verify(ctxOf(t), response.AccessToken)
	if err != nil {
		t.Fatalf("Verify = %v", err)
	}
	if principal.Audience != "https://auth.example.com" {
		t.Errorf("Principal.Audience = %q", principal.Audience)
	}
	refreshed, err := h.refresh(client, secret, response.RefreshToken, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.server.Verify(ctxOf(t), refreshed.AccessToken); err != nil {
		t.Errorf("Verify after refresh = %v", err)
	}
}

func TestAResourceThisServerDoesNotServeIsRefusedAtAuthorize(t *testing.T) {
	h := newHarness(t)
	client := h.publicClient("app", GrantAuthorizationCode)

	for _, resource := range []string{
		"https://evil.example.net/mcp",          // another origin
		"http://auth.example.com/mcp",           // another scheme
		"https://auth.example.com/mcp#fragment", // RFC 8707 section 2
		"/mcp",                                  // not absolute
		"https://user@auth.example.com/mcp",     // userinfo
	} {
		params := authorizeParams(client, "read")
		params.Set("resource", resource)
		_, err := h.server.ParseAuthorizeRequest(ctxOf(t), params)
		var redirect *RedirectError
		if !errors.As(err, &redirect) || redirect.Err.Code != ErrCodeInvalidTarget {
			t.Errorf("resource %q = %v, want an invalid_target redirect", resource, err)
		}
	}

	params := authorizeParams(client, "read")
	params["resource"] = []string{mcpResource, "https://auth.example.com/api"}
	if _, err := h.server.ParseAuthorizeRequest(ctxOf(t), params); !strings.Contains(errString(err), ErrCodeInvalidTarget) {
		t.Errorf("two resources = %v, want invalid_target", err)
	}
}

func TestAResourceResolverDecidesTheAudience(t *testing.T) {
	h := newHarness(t)
	h.server.resourceResolver = func(_ context.Context, issuer, requested string) (string, error) {
		switch requested {
		case "", issuer, issuer + "/mcp":
			return issuer + "/mcp", nil
		}
		return "", errors.New("not a resource here")
	}
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)

	// Naming nothing, and naming the bare host, both land on the MCP
	// endpoint.
	for _, resource := range []string{"", "https://auth.example.com"} {
		response, err := h.server.Token(ctxOf(t), "", exchangeParams(client, secret, h.authorizeFor(client, resource)))
		if err != nil {
			t.Fatal(err)
		}
		if got := audienceOf(t, response.AccessToken); got != mcpResource {
			t.Errorf("resource %q: aud = %v, want %q", resource, got, mcpResource)
		}
	}

	params := authorizeParams(client, "read")
	params.Set("resource", "https://auth.example.com/admin")
	_, err := h.server.ParseAuthorizeRequest(ctxOf(t), params)
	var redirect *RedirectError
	if !errors.As(err, &redirect) || redirect.Err.Code != ErrCodeInvalidTarget {
		t.Errorf("a resource the hook refuses = %v, want an invalid_target redirect", err)
	}
}

// The resource travels through the consent screen in the session, so the
// code the user approves is bound to the resource they were shown.
func TestTheResourceSurvivesTheConsentRoundTrip(t *testing.T) {
	h := newHarness(t)
	client := h.publicClient("browser", GrantAuthorizationCode)
	params := authorizeParams(client, "read")
	params.Set("resource", mcpResource)

	var shown ConsentData
	p := &Provider{server: h.server, ConsentView: func(_ io.Writer, data ConsentData) error { shown = data; return nil }}
	session := newTestSession(nil)

	get, _ := newOAuthWebContext(http.MethodGet, "/oauth/authorize?"+params.Encode(), nil, session)
	get.Set(ownerKey, "user-1")
	if err := p.showConsent(get); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shown.FormAction, url.QueryEscape(mcpResource)) {
		t.Errorf("the form action does not carry the resource: %s", shown.FormAction)
	}

	post, response := newOAuthWebContext(http.MethodPost, "/oauth/authorize",
		url.Values{"_oauth_nonce": {shown.Nonce}, "decision": {"approve"}}, session)
	post.Set(ownerKey, "user-1")
	if err := p.decideConsent(post); err != nil {
		t.Fatal(err)
	}
	location, err := url.Parse(response.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	code := location.Query().Get("code")
	if code == "" {
		t.Fatalf("no code in %s", location)
	}

	token, err := h.server.Token(ctxOf(t), "", url.Values{
		"grant_type": {GrantAuthorizationCode}, "client_id": {client.ID}, "code": {code},
		"redirect_uri": {"https://app.example.com/cb"}, "code_verifier": {testVerifier},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := audienceOf(t, token.AccessToken); got != mcpResource {
		t.Errorf("aud after consent = %v, want %q", got, mcpResource)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
