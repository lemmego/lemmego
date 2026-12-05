package oauth2

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestDeviceCodeHTTPHandlerAndMethodGuard(t *testing.T) {
	h := newHarness(t, func(cfg *Config) { cfg.DeviceInterval = 1 })
	client, secret := h.confidentialClient("mobile-client", GrantDeviceCode, GrantRefreshToken)

	wrongMethod := httptest.NewRecorder()
	h.server.HandleDeviceCode(wrongMethod, httptest.NewRequest(http.MethodGet, "/oauth/device/code", nil))
	if wrongMethod.Code != http.StatusMethodNotAllowed || wrongMethod.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("wrong-method response status=%d Allow=%q", wrongMethod.Code, wrongMethod.Header().Get("Allow"))
	}

	issued := postTo(t, h.server.HandleDeviceCode, url.Values{
		"client_id": {client.ID}, "client_secret": {secret}, "scope": {"read"},
	}, "")
	if issued.Code != http.StatusOK {
		t.Fatalf("device code status=%d body=%s", issued.Code, issued.Body)
	}
	body := decodeBody(t, issued)
	if body["device_code"] == "" || body["user_code"] == "" || body["verification_uri"] == "" {
		t.Fatalf("device authorization response = %#v", body)
	}

	badClient := postTo(t, h.server.HandleDeviceCode, url.Values{"client_id": {"unknown"}}, "")
	if badClient.Code != http.StatusUnauthorized || decodeBody(t, badClient)["error"] != ErrCodeInvalidClient {
		t.Fatalf("unknown-client response status=%d body=%s", badClient.Code, badClient.Body)
	}

	badForm := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/oauth/device/code", strings.NewReader("client_id=%ZZ"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.server.HandleDeviceCode(badForm, request)
	if badForm.Code != http.StatusBadRequest || decodeBody(t, badForm)["error"] != ErrCodeInvalidRequest {
		t.Fatalf("invalid-form response status=%d body=%s", badForm.Code, badForm.Body)
	}
}

func TestDeviceAuthorizationApprovalAndTokenExchange(t *testing.T) {
	h := newHarness(t, func(cfg *Config) { cfg.DeviceInterval = 1 })
	client := h.publicClient("tv", GrantDeviceCode, GrantRefreshToken)
	params := url.Values{"scope": {"read write"}}
	response, err := h.server.AuthorizeDevice(ctxOf(t), client, params)
	if err != nil {
		t.Fatal(err)
	}
	if response.DeviceCode == "" || len(response.UserCode) != 9 || response.ExpiresIn != int64(h.server.cfg.DeviceCodeTTL/time.Second) || response.Interval != 1 {
		t.Fatalf("device authorization response = %#v", response)
	}
	if !strings.Contains(response.VerificationURIComplete, "user_code=") || !strings.HasPrefix(response.VerificationURI, h.server.cfg.Issuer) {
		t.Fatalf("verification links = %#v", response)
	}

	device, foundClient, err := h.server.LookupDeviceAuthorization(ctxOf(t), strings.ToLower(response.UserCode), "person-1")
	if err != nil || device.ClientID != client.ID || foundClient.ID != client.ID {
		t.Fatalf("lookup = %#v, %#v, %v", device, foundClient, err)
	}
	_, err = h.server.ExchangeDeviceCode(ctxOf(t), client, url.Values{"device_code": {response.DeviceCode}})
	if oauthErrorCode(err) != ErrCodeAuthorizationPending {
		t.Fatalf("poll before approval error = %v", err)
	}
	if err := h.server.ApproveDevice(ctxOf(t), response.UserCode, "worker-42", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.server.ApproveDevice(ctxOf(t), response.UserCode, "worker-42", nil); oauthErrorCode(err) != ErrCodeInvalidRequest {
		t.Fatalf("second approval error = %v", err)
	}

	h.clock.Advance(time.Second)
	token, err := h.server.ExchangeDeviceCode(ctxOf(t), client, url.Values{"device_code": {response.DeviceCode}})
	if err != nil {
		t.Fatal(err)
	}
	if token.AccessToken == "" || token.RefreshToken == "" || token.TokenType != "Bearer" || !strings.Contains(token.Scope, "read") || token.ExpiresIn <= 0 {
		t.Fatalf("device token = %#v", token)
	}
}

func TestDeviceAuthorizationRejectsBadScopesCodesAndRateLimitsAttempts(t *testing.T) {
	h := newHarness(t)
	client := h.publicClient("limited", GrantDeviceCode)
	if _, err := h.server.AuthorizeDevice(ctxOf(t), &Client{ID: "wrong"}, url.Values{}); oauthErrorCode(err) != ErrCodeUnauthorizedClient {
		t.Fatalf("unauthorized client error = %v", err)
	}
	client.Scopes = Scopes{"read"}
	if _, err := h.server.AuthorizeDevice(ctxOf(t), client, url.Values{"scope": {"admin"}}); oauthErrorCode(err) != ErrCodeInvalidScope {
		t.Fatalf("out-of-client scope error = %v", err)
	}

	for attempt := 0; attempt < 5; attempt++ {
		_, _, err := h.server.LookupDeviceAuthorization(ctxOf(t), "bad", "same-person")
		if oauthErrorCode(err) != ErrCodeInvalidGrant {
			t.Fatalf("invalid code attempt %d error = %v", attempt+1, err)
		}
	}
	_, _, err := h.server.LookupDeviceAuthorization(ctxOf(t), "bad", "same-person")
	protocolErr, ok := err.(*Error)
	if !ok || protocolErr.Code != ErrCodeAccessDenied || protocolErr.Status != 429 {
		t.Fatalf("rate limit error = %#v", err)
	}
}

func TestDeviceAuthorizationDenyAndExpiryPaths(t *testing.T) {
	h := newHarness(t, func(cfg *Config) { cfg.DeviceCodeTTL = time.Minute })
	client := h.publicClient("phone", GrantDeviceCode)
	response, err := h.server.AuthorizeDevice(ctxOf(t), client, url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.server.DenyDevice(ctxOf(t), response.UserCode); err != nil {
		t.Fatal(err)
	}
	if err := h.server.DenyDevice(ctxOf(t), response.UserCode); oauthErrorCode(err) != ErrCodeInvalidRequest {
		t.Fatalf("second denial error = %v", err)
	}
	_, err = h.server.ExchangeDeviceCode(ctxOf(t), client, url.Values{"device_code": {response.DeviceCode}})
	if oauthErrorCode(err) != ErrCodeAccessDenied {
		t.Fatalf("denied device poll error = %v", err)
	}

	expiring, err := h.server.AuthorizeDevice(ctxOf(t), client, url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(time.Minute)
	if _, _, err := h.server.LookupDeviceAuthorization(ctxOf(t), expiring.UserCode, "person-2"); oauthErrorCode(err) != ErrCodeExpiredToken {
		t.Fatalf("expired code lookup error = %v", err)
	}
	if err := h.server.ApproveDevice(ctxOf(t), expiring.UserCode, "worker-42", nil); oauthErrorCode(err) != ErrCodeExpiredToken {
		t.Fatalf("expired code approval error = %v", err)
	}
}

func TestDeviceUserCodeFormattingAndNormalization(t *testing.T) {
	if got := FormatUserCode("BCDFGHJK"); got != "BCDF-GHJK" {
		t.Fatalf("formatted code = %q", got)
	}
	if got := FormatUserCode("short"); got != "short" {
		t.Fatalf("nonstandard code changed to %q", got)
	}
	if got := NormalizeUserCode(" bcdf-ghjk 123 "); got != "BCDFGHJK" {
		t.Fatalf("normalized code = %q", got)
	}
	code, err := generateUserCode()
	if err != nil || len(code) != userCodeLength {
		t.Fatalf("generated user code = %q, err = %v", code, err)
	}
	for _, r := range code {
		if !strings.ContainsRune(userCodeAlphabet, r) {
			t.Errorf("generated code includes %q", r)
		}
	}
}

func oauthErrorCode(err error) string {
	protocolErr, ok := err.(*Error)
	if !ok || protocolErr == nil {
		return ""
	}
	return protocolErr.Code
}
