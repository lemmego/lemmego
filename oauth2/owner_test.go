package oauth2

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/auth"
)

const authorizeTarget = "/oauth/authorize?client_id=browser&scope=read"

func TestOwnerLoginRequiredRedirectsAndRemembersTheIntendedPage(t *testing.T) {
	h := newHarness(t)
	for name, err := range map[string]error{
		"sentinel": ErrLoginRequired,
		"wrapped":  fmt.Errorf("no session: %w", ErrLoginRequired),
	} {
		t.Run(name, func(t *testing.T) {
			p := &Provider{server: h.server, Owner: func(app.Context) (string, error) { return "", err }}
			session := newTestSession(nil)
			c, response := newOAuthWebContext(http.MethodGet, authorizeTarget, nil, session)
			if err := p.requireResourceOwner(c); err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusFound {
				t.Fatalf("status = %d, want 302", response.Code)
			}
			if got, want := response.Header().Get("Location"), "/login?redirect="+url.QueryEscape(authorizeTarget); got != want {
				t.Errorf("Location = %q, want %q", got, want)
			}
			if got := session.get(auth.IntendedKey); got != authorizeTarget {
				t.Errorf("intended page in the session = %v, want %q", got, authorizeTarget)
			}
		})
	}
}

// A form post is not remembered: replaying it as a GET is a different request.
func TestALoginRedirectFromAPostIsNotRemembered(t *testing.T) {
	h := newHarness(t)
	p := &Provider{server: h.server, Owner: func(app.Context) (string, error) { return "", ErrLoginRequired }}
	session := newTestSession(nil)
	c, response := newOAuthWebContext(http.MethodPost, "/oauth/authorize", url.Values{"decision": {"approve"}}, session)
	if err := p.requireResourceOwner(c); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", response.Code)
	}
	if session.has(auth.IntendedKey) {
		t.Errorf("a POST was remembered as the intended page: %v", session.get(auth.IntendedKey))
	}
}

func TestOwnerErrorIsForbiddenNotARedirect(t *testing.T) {
	h := newHarness(t)
	p := &Provider{server: h.server, Owner: func(app.Context) (string, error) {
		return "", errors.New("a member of another tenant")
	}}

	session := newTestSession(nil)
	c, response := newOAuthWebContext(http.MethodGet, authorizeTarget, nil, session)
	if err := p.requireResourceOwner(c); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", response.Code)
	}
	if location := response.Header().Get("Location"); location != "" {
		t.Errorf("a signed-in visitor was redirected to %q", location)
	}
	if session.has(auth.IntendedKey) {
		t.Error("a refusal remembered an intended page")
	}
	if strings.Contains(response.Body.String(), "another tenant") {
		t.Error("the application's error text was shown to the visitor")
	}

	c, response = newOAuthWebContext(http.MethodGet, authorizeTarget, nil, newTestSession(nil))
	c.Request().Header.Set("Accept", "application/json")
	if err := p.requireResourceOwner(c); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), ErrCodeAccessDenied) {
		t.Errorf("JSON refusal status = %d body = %s", response.Code, response.Body.String())
	}
}

func TestOwnerTakesPrecedenceOverResourceOwner(t *testing.T) {
	h := newHarness(t)
	p := &Provider{
		server: h.server,
		Owner:  func(app.Context) (string, error) { return "owner-7", nil },
		ResourceOwner: func(app.Context) (string, bool) {
			t.Error("ResourceOwner was consulted although Owner is set")
			return "", false
		},
	}
	c, response := newOAuthWebContext(http.MethodGet, authorizeTarget, nil, newTestSession(nil))
	if err := p.requireResourceOwner(c); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || c.Get(ownerKey) != "owner-7" {
		t.Errorf("status = %d owner = %v", response.Code, c.Get(ownerKey))
	}
}

// An application that set only ResourceOwner sees what it always did, plus
// the intended page.
func TestResourceOwnerAloneIsUnchanged(t *testing.T) {
	h := newHarness(t)
	signedIn := false
	p := &Provider{server: h.server, ResourceOwner: func(app.Context) (string, bool) { return "user-3", signedIn }}

	session := newTestSession(nil)
	c, response := newOAuthWebContext(http.MethodGet, authorizeTarget, nil, session)
	if err := p.requireResourceOwner(c); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusFound || response.Header().Get("Location") != "/login?redirect="+url.QueryEscape(authorizeTarget) {
		t.Errorf("status = %d Location = %q", response.Code, response.Header().Get("Location"))
	}

	signedIn = true
	c, response = newOAuthWebContext(http.MethodGet, authorizeTarget, nil, newTestSession(nil))
	if err := p.requireResourceOwner(c); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || c.Get(ownerKey) != "user-3" {
		t.Errorf("status = %d owner = %v", response.Code, c.Get(ownerKey))
	}
}

func TestConsentPageIsGivenTheIssuerAndResource(t *testing.T) {
	h := newHarness(t)
	client := h.publicClient("browser", GrantAuthorizationCode)
	params := authorizeParams(client, "read")
	params.Set("resource", mcpResource)

	var shown ConsentData
	called := 0
	p := &Provider{
		server: h.server,
		ConsentView: func(io.Writer, ConsentData) error {
			t.Error("ConsentView was used although ConsentPage is set")
			return nil
		},
		ConsentPage: func(c app.Context, data ConsentData) error {
			called++
			shown = data
			return c.SetStatus(http.StatusOK).JSON(app.M{"component": "OAuth/Consent"})
		},
	}
	session := newTestSession(nil)

	get, response := newOAuthWebContext(http.MethodGet, "/oauth/authorize?"+params.Encode(), nil, session)
	get.Set(ownerKey, "user-1")
	if err := p.showConsent(get); err != nil {
		t.Fatal(err)
	}
	if called != 1 || response.Code != http.StatusOK {
		t.Fatalf("ConsentPage called %d times, status %d", called, response.Code)
	}
	if shown.Issuer != "https://auth.example.com" || shown.Resource != mcpResource || shown.Audience != mcpResource {
		t.Errorf("issuer = %q resource = %q audience = %q", shown.Issuer, shown.Resource, shown.Audience)
	}
	if shown.Nonce == "" || !strings.Contains(shown.FormAction, url.QueryEscape(mcpResource)) {
		t.Errorf("nonce = %q form action = %q", shown.Nonce, shown.FormAction)
	}

	// The decision posted from the application's page completes as before,
	// and the token is for the resource that was shown.
	post, decided := newOAuthWebContext(http.MethodPost, "/oauth/authorize",
		url.Values{"_oauth_nonce": {shown.Nonce}, "decision": {"approve"}}, session)
	post.Set(ownerKey, "user-1")
	if err := p.decideConsent(post); err != nil {
		t.Fatal(err)
	}
	location, err := url.Parse(decided.Header().Get("Location"))
	if err != nil || location.Query().Get("code") == "" {
		t.Fatalf("decision redirect = %q", decided.Header().Get("Location"))
	}
	token, err := h.server.Token(ctxOf(t), "", url.Values{
		"grant_type": {GrantAuthorizationCode}, "client_id": {client.ID}, "code": {location.Query().Get("code")},
		"redirect_uri": {"https://app.example.com/cb"}, "code_verifier": {testVerifier},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := audienceOf(t, token.AccessToken); got != mcpResource {
		t.Errorf("aud = %v, want %q", got, mcpResource)
	}
}

// Without a resource the consent page still learns the audience the token
// will carry.
func TestConsentDataNamesTheDefaultAudience(t *testing.T) {
	h := newHarness(t)
	client := h.publicClient("browser", GrantAuthorizationCode)
	request, err := h.server.ParseAuthorizeRequest(ctxOf(t), authorizeParams(client, "read"))
	if err != nil {
		t.Fatal(err)
	}
	data := h.server.ConsentDataFor(request, "", "nonce")
	if data.Resource != "" || data.Audience != "https://auth.example.com" || data.Issuer != "https://auth.example.com" {
		t.Errorf("resource = %q audience = %q issuer = %q", data.Resource, data.Audience, data.Issuer)
	}
}
