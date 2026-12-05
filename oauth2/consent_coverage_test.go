package oauth2

import (
	"bytes"
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestConsentDataIncludesScopeDescriptionsAndTrustedFormContext(t *testing.T) {
	h := newHarness(t)
	client := &Client{ID: "browser", Name: "Example <App>", FirstParty: false}
	request := &AuthorizeRequest{
		Client:              client,
		RedirectURI:         "https://client.example/callback",
		State:               "opaque-state",
		Scopes:              Scopes{Wildcard, "read", "unknown"},
		CodeChallenge:       "challenge",
		CodeChallengeMethod: "S256",
	}
	data := h.server.ConsentDataFor(request, "csrf", "nonce")
	if data.ClientID != "browser" || data.ClientName != "Example <App>" || data.RedirectHost != "client.example" || data.FormAction == "" || data.CSRFToken != "csrf" || data.Nonce != "nonce" || !data.Untrusted {
		t.Fatalf("consent data = %#v", data)
	}
	if len(data.Scopes) != 3 || data.Scopes[0].Description != "Full access to everything in your account" || data.Scopes[1].Description != "Read your things" || data.Scopes[2].Description != "" {
		t.Fatalf("scope descriptions = %#v", data.Scopes)
	}
	query := strings.TrimPrefix(data.FormAction, h.server.cfg.RoutePrefix+"/authorize?")
	values, err := url.ParseQuery(query)
	if err != nil {
		t.Fatal(err)
	}
	if values.Get("state") != request.State || values.Get("code_challenge") != request.CodeChallenge || values.Get("code_challenge_method") != request.CodeChallengeMethod {
		t.Fatalf("consent form query = %v", values)
	}

	trusted := *request
	trusted.Client = &Client{ID: "first-party", FirstParty: true}
	trusted.RedirectURI = "not an absolute URI"
	trusted.State = ""
	trusted.CodeChallenge = ""
	data = h.server.ConsentDataFor(&trusted, "", "n")
	if data.Untrusted || data.RedirectHost != trusted.RedirectURI {
		t.Fatalf("first-party or relative URI handling = %#v", data)
	}
	values, err = url.ParseQuery(strings.TrimPrefix(data.FormAction, h.server.cfg.RoutePrefix+"/authorize?"))
	if err != nil {
		t.Fatal(err)
	}
	if values.Has("state") || values.Has("code_challenge") {
		t.Fatalf("empty optional parameters were included: %v", values)
	}
}

func TestPendingConsentIsBoundToTheRequestAndRoundTrips(t *testing.T) {
	h := newHarness(t)
	request := &AuthorizeRequest{
		Client:              &Client{ID: "client"},
		RedirectURI:         "https://client.example/callback",
		State:               "state",
		Scopes:              Scopes{"read", "write"},
		CodeChallenge:       "challenge",
		CodeChallengeMethod: "S256",
	}
	pending, err := h.server.NewPendingConsent(request, "session-one")
	if err != nil {
		t.Fatal(err)
	}
	if !pending.Matches(pending.Nonce, h.clock.Now()) || pending.Matches("wrong", h.clock.Now()) || pending.Matches(pending.Nonce, pending.ExpiresAt.Add(time.Second)) {
		t.Fatalf("pending consent nonce or expiry validation failed: %#v", pending)
	}
	if (&PendingConsent{}).Matches("anything", h.clock.Now()) || (*PendingConsent)(nil).Matches("anything", h.clock.Now()) {
		t.Fatal("empty and nil consent unexpectedly matched")
	}

	otherSession, err := h.server.NewPendingConsent(request, "session-two")
	if err != nil {
		t.Fatal(err)
	}
	if pending.Nonce == otherSession.Nonce {
		t.Fatal("consent nonce was not bound to its session")
	}

	encoded, err := pending.Encode()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodePendingConsent("  " + encoded + " ")
	if err != nil {
		t.Fatal(err)
	}
	if !decoded.Matches(pending.Nonce, h.clock.Now()) || decoded.ClientID != request.Client.ID || strings.Join(decoded.Scopes, " ") != "read write" {
		t.Fatalf("decoded consent = %#v", decoded)
	}
	rebuilt := decoded.Request(request.Client)
	if rebuilt.Client != request.Client || rebuilt.RedirectURI != request.RedirectURI || rebuilt.State != request.State || !rebuilt.Scopes.Equal(request.Scopes) || rebuilt.CodeChallengeMethod != request.CodeChallengeMethod {
		t.Fatalf("rebuilt request = %#v", rebuilt)
	}
}

func TestPendingConsentAndDecoderReportInvalidState(t *testing.T) {
	request := &AuthorizeRequest{Client: &Client{ID: "client"}}
	if _, err := (&Server{keys: &keyringHolder{}}).NewPendingConsent(request, "session"); err == nil {
		t.Fatal("consent was created without signing keys")
	}
	if _, err := DecodePendingConsent("%%%not-base64%%%"); err == nil {
		t.Fatal("malformed base64 was accepted")
	}
	if _, err := DecodePendingConsent(base64.RawURLEncoding.EncodeToString([]byte("not-json"))); err == nil {
		t.Fatal("malformed JSON was accepted")
	}
}

func TestConsentAndDeviceTemplatesEscapeUserControlledContent(t *testing.T) {
	var consent bytes.Buffer
	if err := renderConsent(&consent, ConsentData{
		ClientName: "<script>alert(1)</script>",
		Scopes:     []ConsentScope{{Name: "read", Description: "Read data"}},
		FormAction: "/oauth/authorize",
		Nonce:      "nonce",
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(consent.String(), "<script>") || !strings.Contains(consent.String(), "&lt;script&gt;") {
		t.Fatalf("consent template did not escape the client name: %s", consent.String())
	}

	for _, render := range []struct {
		name string
		fn   func(*bytes.Buffer) error
	}{
		{"prompt", func(w *bytes.Buffer) error {
			return renderDevicePrompt(w, DeviceData{UserCode: "ABCD-EFGH", Error: "Unknown code"})
		}},
		{"confirm", func(w *bytes.Buffer) error {
			return renderDeviceConfirm(w, DeviceData{ClientName: "Browser", Scopes: []ConsentScope{{Name: "read"}}})
		}},
		{"done", func(w *bytes.Buffer) error { return renderDeviceDone(w, DeviceData{Message: "Approved"}) }},
	} {
		t.Run(render.name, func(t *testing.T) {
			var body bytes.Buffer
			if err := render.fn(&body); err != nil || body.Len() == 0 {
				t.Fatalf("render error = %v, body = %q", err, body.String())
			}
		})
	}
}
