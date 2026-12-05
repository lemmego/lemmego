package oauth2

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"lemmego.org/app"
)

type oauthWebContext struct {
	app.Context
	session map[string]any
}

func newOAuthWebContext(method, target string, form url.Values, session map[string]any) (*oauthWebContext, *httptest.ResponseRecorder) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	request := httptest.NewRequest(method, target, body)
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	response := httptest.NewRecorder()
	return &oauthWebContext{Context: app.NewContext(nil, response, request), session: session}, response
}

func (c *oauthWebContext) Session(key string) any { return c.session[key] }

func (c *oauthWebContext) PopSession(key string) any {
	value := c.session[key]
	delete(c.session, key)
	return value
}

func (c *oauthWebContext) PutSession(key string, value any) app.SessionGetSetter {
	c.session[key] = value
	return c
}

func TestBrowserConsentApprovalAndDenial(t *testing.T) {
	h := newHarness(t)
	client := h.publicClient("browser", GrantAuthorizationCode)
	params := url.Values{
		"client_id": {client.ID}, "response_type": {"code"},
		"redirect_uri": {"https://app.example.com/cb"}, "scope": {"read write"},
		"code_challenge": {ChallengeFor(testVerifier)}, "code_challenge_method": {"S256"}, "state": {"state-7"},
	}
	var shown ConsentData
	p := &Provider{server: h.server, ConsentView: func(_ io.Writer, data ConsentData) error { shown = data; return nil }}

	for _, decision := range []string{"approve", "deny"} {
		t.Run(decision, func(t *testing.T) {
			session := make(map[string]any)
			get, getResponse := newOAuthWebContext(http.MethodGet, "/oauth/authorize?"+params.Encode(), nil, session)
			get.Set(ownerKey, "user-1")
			get.Set("_token", "csrf")
			if err := p.showConsent(get); err != nil {
				t.Fatal(err)
			}
			if getResponse.Code != http.StatusOK || shown.ClientName != client.Name || shown.CSRFToken != "csrf" || shown.Nonce == "" {
				t.Fatalf("consent page status=%d data=%#v", getResponse.Code, shown)
			}
			post, postResponse := newOAuthWebContext(http.MethodPost, "/oauth/authorize", url.Values{
				"_oauth_nonce": {shown.Nonce}, "decision": {decision},
				"scope": {"read"},
			}, session)
			post.Set(ownerKey, "user-1")
			if err := p.decideConsent(post); err != nil {
				t.Fatal(err)
			}
			if postResponse.Code != http.StatusFound {
				t.Fatalf("decision response status=%d body=%s", postResponse.Code, postResponse.Body.String())
			}
			location := postResponse.Header().Get("Location")
			if decision == "approve" && (!strings.Contains(location, "code=") || !strings.Contains(location, "state=state-7")) {
				t.Fatalf("approval redirect = %q", location)
			}
			if decision == "deny" && (!strings.Contains(location, "error=access_denied") || !strings.Contains(location, "state=state-7")) {
				t.Fatalf("denial redirect = %q", location)
			}
		})
	}
}

func TestConsentRejectsMissingAndStaleSessionState(t *testing.T) {
	h := newHarness(t)
	p := &Provider{server: h.server}
	request, response := newOAuthWebContext(http.MethodPost, "/oauth/authorize", url.Values{"decision": {"approve"}}, map[string]any{})
	request.Request().Header.Set("Accept", "application/json")
	if err := p.decideConsent(request); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), ErrCodeInvalidRequest) {
		t.Fatalf("missing session state response status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestDevicePagesAndRateLimitKey(t *testing.T) {
	h := newHarness(t)
	var shown DeviceData
	p := &Provider{server: h.server, DeviceView: func(_ io.Writer, data DeviceData) error { shown = data; return nil }}
	ctx, response := newOAuthWebContext(http.MethodGet, "/oauth/device", nil, nil)
	ctx.Set("_token", "csrf")
	if err := p.showDeviceForm(ctx); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || shown.FormAction != h.server.cfg.RoutePrefix+"/device" || shown.CSRFToken != "csrf" {
		t.Fatalf("device prompt status=%d data=%#v", response.Code, shown)
	}

	ctx, response = newOAuthWebContext(http.MethodGet, "/oauth/device?user_code=bad-code", nil, nil)
	if err := p.showDeviceForm(ctx); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || shown.Error == "" {
		t.Fatalf("invalid device code status=%d data=%#v", response.Code, shown)
	}

	ctx, response = newOAuthWebContext(http.MethodPost, "/oauth/device", url.Values{"user_code": {"bad-code"}, "decision": {"approve"}}, nil)
	if err := p.submitDeviceCode(ctx); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || shown.Error == "" {
		t.Fatalf("failed device approval status=%d data=%#v", response.Code, shown)
	}

	remote, _ := newOAuthWebContext(http.MethodGet, "/", nil, nil)
	remote.Request().RemoteAddr = "192.0.2.10:4567"
	if got := deviceLimitKey(remote); got != "192.0.2.10" {
		t.Fatalf("remote rate-limit key = %q", got)
	}
	remote.Request().Header.Set("X-Forwarded-For", "198.51.100.2, 10.0.0.1")
	if got := deviceLimitKey(remote); got != "198.51.100.2" {
		t.Fatalf("forwarded rate-limit key = %q", got)
	}
}

func TestDeviceConfirmationAndDecisionsRenderTheirCompletedPages(t *testing.T) {
	for _, decision := range []string{"approve", "deny"} {
		t.Run(decision, func(t *testing.T) {
			h := newHarness(t)
			client := h.publicClient("browser", GrantDeviceCode)
			issued, err := h.server.AuthorizeDevice(ctxOf(t), client, url.Values{"scope": {"read"}})
			if err != nil {
				t.Fatal(err)
			}

			var shown DeviceData
			provider := &Provider{
				server: h.server,
				DeviceView: func(_ io.Writer, data DeviceData) error {
					shown = data
					return nil
				},
			}
			confirm, confirmationResponse := newOAuthWebContext(http.MethodGet,
				"/oauth/device?user_code="+url.QueryEscape(issued.UserCode), nil, nil)
			confirm.Set("_token", "csrf-token")
			if err := provider.showDeviceForm(confirm); err != nil {
				t.Fatal(err)
			}
			if confirmationResponse.Code != http.StatusOK || shown.ClientName != client.Name ||
				shown.FormAction != h.server.cfg.RoutePrefix+"/device" || shown.CSRFToken != "csrf-token" ||
				len(shown.Scopes) != 1 || shown.Scopes[0].Name != "read" || shown.Scopes[0].Description != "Read your things" {
				t.Fatalf("confirmation status=%d data=%#v", confirmationResponse.Code, shown)
			}

			form, response := newOAuthWebContext(http.MethodPost, "/oauth/device", url.Values{
				"user_code": {issued.UserCode}, "decision": {decision},
			}, nil)
			form.Set(ownerKey, "worker-42")
			if err := provider.submitDeviceCode(form); err != nil {
				t.Fatal(err)
			}
			want := "You can go back to your device now."
			if decision == "deny" {
				want = "The request was refused."
			}
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), want) {
				t.Fatalf("completion status=%d body=%s, want %q", response.Code, response.Body.String(), want)
			}
		})
	}
}
