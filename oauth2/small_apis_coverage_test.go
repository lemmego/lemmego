package oauth2

import (
	"errors"
	"net/url"
	"testing"
	"time"
)

func TestScopeAndPrincipalConvenienceChecks(t *testing.T) {
	scopes := ParseScopes("profile email")
	if !scopes.HasAny(ParseScopes("other email")) || !scopes.HasAny(nil) {
		t.Fatal("HasAny did not report an overlap or the empty request")
	}
	if scopes.HasAny(ParseScopes("other missing")) {
		t.Fatal("HasAny reported an unrelated scope")
	}
	principal := &Principal{UserID: "worker-1", Scopes: scopes, ExpiresAt: time.Now()}
	if !principal.HasScope("profile") || !principal.HasAllScopes("email", "profile") || !principal.HasAnyScope("missing", "email") {
		t.Fatal("principal scope helpers rejected granted scopes")
	}
	if principal.HasAnyScope("missing") || principal.IsClientCredentials() {
		t.Fatal("principal scope or user classification is wrong")
	}
	principal.UserID = ""
	if !principal.IsClientCredentials() {
		t.Fatal("client credentials principal was not identified")
	}
}

func TestMemoryLimiterReportsSizeAndResetsExpiredWindows(t *testing.T) {
	clock := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	limiter := NewMemoryLimiterWithSize(2)
	limiter.clock = func() time.Time { return clock }
	if ok, wait := limiter.Allow(nil, "a", 1, time.Minute); !ok || wait != 0 {
		t.Fatalf("first attempt = %t, %v", ok, wait)
	}
	if limiter.Len() != 1 {
		t.Fatalf("Len = %d, want 1", limiter.Len())
	}
	if ok, wait := limiter.Allow(nil, "a", 1, time.Minute); ok || wait != time.Minute {
		t.Fatalf("limited attempt = %t, %v", ok, wait)
	}
	clock = clock.Add(time.Minute)
	if ok, _ := limiter.Allow(nil, "a", 1, time.Minute); !ok {
		t.Fatal("expired window did not reset")
	}
	limiter.Allow(nil, "b", 1, time.Minute)
	limiter.Allow(nil, "c", 1, time.Minute)
	if limiter.Len() != 2 {
		t.Fatalf("bounded Len = %d, want 2", limiter.Len())
	}
	if ok, _ := NewMemoryLimiter().Allow(nil, "x", 0, time.Minute); !ok {
		t.Fatal("non-positive limits should be unlimited")
	}
}

func TestRedirectErrorsAndStaticKeySources(t *testing.T) {
	protocolErr := &Error{Code: "access_denied", Description: "not approved", URI: "https://example.test/errors/access"}
	redirect := &RedirectError{RedirectURI: "fieldbubble://callback?source=mobile", State: "state-value", Err: protocolErr}
	if redirect.Error() != protocolErr.Error() || !errors.Is(redirect, protocolErr) {
		t.Fatal("RedirectError did not expose its protocol error")
	}
	location, err := url.Parse(redirect.Location())
	if err != nil {
		t.Fatal(err)
	}
	query := location.Query()
	for key, want := range map[string]string{
		"source": "mobile", "state": "state-value", "error": "access_denied",
		"error_description": "not approved", "error_uri": "https://example.test/errors/access",
	} {
		if got := query.Get(key); got != want {
			t.Errorf("redirect query %s = %q, want %q", key, got, want)
		}
	}
	if got := SuccessRedirect("fieldbubble://callback?source=mobile", "code", "state"); got == "" {
		t.Fatal("SuccessRedirect returned an empty location")
	}

	if keys, err := (StaticKeySource{}).Load(); err == nil || keys != nil {
		t.Fatalf("empty static key source = %v, %v", keys, err)
	}
}
