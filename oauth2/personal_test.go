package oauth2

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func (h *harness) personalAccessClient() {
	h.t.Helper()
	client := &Client{
		ID: PersonalAccessClientID, Name: "Personal tokens",
		GrantTypes: []string{GrantPersonalAccess}, Confidential: true, FirstParty: true,
		CreatedAt: h.clock.Now(), UpdatedAt: h.clock.Now(),
	}
	if err := h.store.CreateClient(ctxOf(h.t), client); err != nil {
		h.t.Fatal(err)
	}
}

// grantFor runs the authorization code grant for one user and returns the
// token response, refresh token included.
func (h *harness) grantFor(client *Client, secret, userID, scope string) *TokenResponse {
	h.t.Helper()
	request, err := h.server.ParseAuthorizeRequest(ctxOf(h.t), authorizeParams(client, scope))
	if err != nil {
		h.t.Fatal(err)
	}
	code, err := h.server.GrantAuthorization(ctxOf(h.t), request, userID, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	response, err := h.exchange(client, secret, code, testVerifier)
	if err != nil {
		h.t.Fatal(err)
	}
	return response
}

func TestIssuePersonalAccessTokenForAResource(t *testing.T) {
	h := newHarness(t)
	h.personalAccessClient()

	response, token, err := h.server.IssuePersonalAccessToken(ctxOf(t), PersonalAccessTokenRequest{
		UserID: "user-1", Name: "Claude", Scopes: Scopes{"read"}, Resource: mcpResource,
	})
	if err != nil {
		t.Fatal(err)
	}
	if token.ClientID != PersonalAccessClientID || token.Audience != mcpResource || response.RefreshToken != "" {
		t.Errorf("client = %q audience = %q refresh = %q", token.ClientID, token.Audience, response.RefreshToken)
	}
	if got := audienceOf(t, response.AccessToken); got != mcpResource {
		t.Errorf("aud = %v, want %q", got, mcpResource)
	}
	if _, err := h.server.VerifyFor(ctxOf(t), response.AccessToken, mcpResource); err != nil {
		t.Errorf("VerifyFor the resource = %v", err)
	}
	if _, err := h.server.Verify(ctxOf(t), response.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("Verify for the default audience = %v, want ErrInvalidToken", err)
	}
}

// The resource is resolved under the issuer the context carries, so a
// per-host application issues a token for its own host and no other.
func TestIssuePersonalAccessTokenResolvesUnderTheContextIssuer(t *testing.T) {
	h := newHarness(t)
	h.server.issuerResolver = func(*http.Request) (string, bool) { return "", false }
	h.personalAccessClient()
	ctx := WithIssuer(ctxOf(t), "https://acme.example.com")

	_, token, err := h.server.IssuePersonalAccessToken(ctx, PersonalAccessTokenRequest{
		UserID: "user-1", Scopes: Scopes{"read"}, Resource: "https://acme.example.com/mcp",
	})
	if err != nil {
		t.Fatal(err)
	}
	if token.Audience != "https://acme.example.com/mcp" {
		t.Errorf("audience = %q", token.Audience)
	}

	_, _, err = h.server.IssuePersonalAccessToken(ctx, PersonalAccessTokenRequest{
		UserID: "user-1", Scopes: Scopes{"read"}, Resource: "https://other.example.com/mcp",
	})
	if protocolCode(err) != ErrCodeInvalidTarget {
		t.Errorf("another host's resource = %v, want invalid_target", err)
	}
}

func TestPersonalAccessTokenLifetimeIsCappedByConfiguration(t *testing.T) {
	h := newHarness(t)
	h.personalAccessClient()
	configured := h.server.cfg.PersonalTokenTTL
	now := h.clock.Now()

	for _, c := range []struct {
		name string
		ttl  time.Duration
		want time.Duration
	}{
		{"default", 0, configured},
		{"shorter", 30 * 24 * time.Hour, 30 * 24 * time.Hour},
		{"longer is cut", 10 * configured, configured},
	} {
		_, token, err := h.server.IssuePersonalAccessToken(ctxOf(t), PersonalAccessTokenRequest{
			UserID: "user-1", Scopes: Scopes{"read"}, TTL: c.ttl,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := token.ExpiresAt.Sub(now); got != c.want {
			t.Errorf("%s: lifetime = %v, want %v", c.name, got, c.want)
		}
	}

	if _, _, err := h.server.IssuePersonalAccessToken(ctxOf(t), PersonalAccessTokenRequest{
		UserID: "user-1", TTL: -time.Hour,
	}); protocolCode(err) != ErrCodeInvalidRequest {
		t.Errorf("negative lifetime = %v, want invalid_request", err)
	}
}

// CreatePersonalAccessToken keeps the default audience even where a resolver
// would send an absent resource elsewhere.
func TestCreatePersonalAccessTokenKeepsTheDefaultAudience(t *testing.T) {
	h := newHarness(t)
	h.server.resourceResolver = func(_ context.Context, issuer, requested string) (string, error) {
		return issuer + "/mcp", nil
	}
	h.personalAccessClient()

	_, token, err := h.server.CreatePersonalAccessToken(ctxOf(t), "user-1", "laptop", Scopes{"read"})
	if err != nil {
		t.Fatal(err)
	}
	if token.Audience != "https://auth.example.com" || token.ExpiresAt.Sub(h.clock.Now()) != h.server.cfg.PersonalTokenTTL {
		t.Errorf("audience = %q expires = %v", token.Audience, token.ExpiresAt)
	}
}

func TestPersonalAccessTokensListsOnlyTheUsersLiveTokens(t *testing.T) {
	h := newHarness(t)
	h.personalAccessClient()
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)
	ctx := ctxOf(t)

	issue := func(user, name string, ttl time.Duration) *AccessToken {
		t.Helper()
		_, token, err := h.server.IssuePersonalAccessToken(ctx, PersonalAccessTokenRequest{
			UserID: user, Name: name, Scopes: Scopes{"read"}, TTL: ttl,
		})
		if err != nil {
			t.Fatal(err)
		}
		h.clock.Advance(time.Minute)
		return token
	}
	short := issue("user-1", "short", time.Hour)
	revoked := issue("user-1", "revoked", 0)
	older := issue("user-1", "older", 0)
	newer := issue("user-1", "newer", 0)
	issue("user-2", "someone else's", 0)
	h.grantFor(client, secret, "user-1", "read") // an application's token, not a personal one

	if err := h.server.RevokePersonalAccessToken(ctx, "user-1", revoked.ID); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(2 * time.Hour) // short has expired

	tokens, err := h.server.PersonalAccessTokens(ctx, "user-1")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, token := range tokens {
		names = append(names, token.Name)
	}
	if len(tokens) != 2 || tokens[0].ID != newer.ID || tokens[1].ID != older.ID {
		t.Errorf("listed %v, want [newer older]", names)
	}
	_ = short
}

func TestRevokePersonalAccessTokenRefusesATokenThatIsNotTheUsers(t *testing.T) {
	h := newHarness(t)
	h.personalAccessClient()
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)
	ctx := ctxOf(t)

	response, token, err := h.server.CreatePersonalAccessToken(ctx, "user-1", "laptop", Scopes{"read"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.server.RevokePersonalAccessToken(ctx, "user-2", token.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user's revoke = %v, want ErrNotFound", err)
	}
	if _, err := h.server.Verify(ctx, response.AccessToken); err != nil {
		t.Errorf("the token died at another user's hand: %v", err)
	}

	// An application's token is not a personal one, even for its own user.
	app := h.grantFor(client, secret, "user-1", "read")
	principal, err := h.server.Verify(ctx, app.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.server.RevokePersonalAccessToken(ctx, "user-1", principal.TokenID); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoking an application's token = %v, want ErrNotFound", err)
	}
	if err := h.server.RevokePersonalAccessToken(ctx, "user-1", "no-such-token"); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoking a missing token = %v, want ErrNotFound", err)
	}

	if err := h.server.RevokePersonalAccessToken(ctx, "user-1", token.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.server.Verify(ctx, response.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("a revoked token verified: %v", err)
	}
}

func TestAuthorizationsGroupsLiveGrantsByClient(t *testing.T) {
	h := newHarness(t)
	h.personalAccessClient()
	ctx := ctxOf(t)
	first, firstSecret := h.confidentialClient("first", GrantAuthorizationCode, GrantRefreshToken)
	second, secondSecret := h.confidentialClient("second", GrantAuthorizationCode, GrantRefreshToken)
	gone, goneSecret := h.confidentialClient("gone", GrantAuthorizationCode, GrantRefreshToken)

	h.grantFor(first, firstSecret, "user-1", "read")
	h.clock.Advance(time.Minute)
	h.grantFor(first, firstSecret, "user-1", "write")
	h.clock.Advance(time.Minute)
	h.grantFor(second, secondSecret, "user-1", "read")
	h.grantFor(gone, goneSecret, "user-1", "read")
	h.grantFor(second, secondSecret, "user-2", "admin")
	if _, _, err := h.server.CreatePersonalAccessToken(ctx, "user-1", "laptop", Scopes{"read"}); err != nil {
		t.Fatal(err)
	}
	// A revoked client is not listed even if its tokens were somehow left
	// live: the flag is set directly, without RevokeClient's cascade.
	gone.Revoked = true
	if err := h.store.UpdateClient(ctx, gone); err != nil {
		t.Fatal(err)
	}

	// Every access token has expired; the refresh tokens keep the grants
	// alive, and the expiry reported is theirs.
	h.clock.Advance(h.server.cfg.AccessTokenTTL + time.Minute)

	grants, err := h.server.Authorizations(ctx, "user-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(grants) != 2 {
		t.Fatalf("got %d authorizations, want 2: %#v", len(grants), grants)
	}
	if grants[0].Client.ID != second.ID || grants[1].Client.ID != first.ID {
		t.Errorf("order = [%s %s], want [second first]", grants[0].Client.ID, grants[1].Client.ID)
	}
	if got := grants[1].Scopes.String(); got != "read write" {
		t.Errorf("first's scopes = %q, want the union", got)
	}
	if grants[1].Audience != "https://auth.example.com" {
		t.Errorf("first's audience = %q", grants[1].Audience)
	}
	if !grants[1].ExpiresAt.After(h.clock.Now()) {
		t.Errorf("first's expiry %v is not the refresh token's", grants[1].ExpiresAt)
	}
	if !grants[1].CreatedAt.Before(grants[0].CreatedAt) {
		t.Errorf("first was granted at %v, after second at %v", grants[1].CreatedAt, grants[0].CreatedAt)
	}
}

func TestRevokeAuthorizationRevokesAccessAndRefreshTokens(t *testing.T) {
	h := newHarness(t)
	h.personalAccessClient()
	ctx := ctxOf(t)
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)

	mine := h.grantFor(client, secret, "user-1", "read")
	theirs := h.grantFor(client, secret, "user-2", "read")
	pat, _, err := h.server.CreatePersonalAccessToken(ctx, "user-1", "laptop", Scopes{"read"})
	if err != nil {
		t.Fatal(err)
	}

	if err := h.server.RevokeAuthorization(ctx, "user-1", client.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.server.Verify(ctx, mine.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("the access token survived: %v", err)
	}
	if _, err := h.server.Token(ctx, "", url.Values{
		"grant_type": {GrantRefreshToken}, "refresh_token": {mine.RefreshToken},
		"client_id": {client.ID}, "client_secret": {secret},
	}); protocolCode(err) != ErrCodeInvalidGrant {
		t.Errorf("the refresh token survived: %v", err)
	}
	if grants, err := h.server.Authorizations(ctx, "user-1"); err != nil || len(grants) != 0 {
		t.Errorf("still listed: %#v %v", grants, err)
	}

	// Another user's grant to the same client, and the user's own personal
	// tokens, are untouched.
	if _, err := h.server.Verify(ctx, theirs.AccessToken); err != nil {
		t.Errorf("another user's grant was revoked: %v", err)
	}
	if _, err := h.server.Verify(ctx, pat.AccessToken); err != nil {
		t.Errorf("a personal access token was revoked: %v", err)
	}
	if err := h.server.RevokeAuthorization(ctx, "user-1", PersonalAccessClientID); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoking the personal access client = %v, want ErrNotFound", err)
	}
}
