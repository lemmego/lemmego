package webhook_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"lemmego.org/webhook"
)

// The Standard Webhooks specification's own example, so a receiver using
// any of its libraries accepts what Sign makes.
func TestSignMatchesTheStandardWebhooksExample(t *testing.T) {
	got, err := webhook.Sign("whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw", "msg_p5jXN8AQM9LWM0D4loKWxJek",
		time.Unix(1614265330, 0), []byte(`{"test": 2432232314}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="; got != want {
		t.Fatalf("signature = %s, want %s", got, want)
	}
}

func headers(t *testing.T, secret, id string, at time.Time, body []byte) http.Header {
	t.Helper()
	signature, err := webhook.Sign(secret, id, at, body)
	if err != nil {
		t.Fatal(err)
	}
	h := http.Header{}
	h.Set(webhook.HeaderID, id)
	h.Set(webhook.HeaderTimestamp, strconv.FormatInt(at.Unix(), 10))
	h.Set(webhook.HeaderSignature, signature)
	return h
}

func TestVerify(t *testing.T) {
	secret, err := webhook.NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"event":"feedback.created"}`)
	now := time.Now()

	if err := webhook.Verify(secret, headers(t, secret, "msg_1", now, body), body, 0); err != nil {
		t.Errorf("a genuine message: %v", err)
	}
	if err := webhook.Verify(secret, headers(t, secret, "msg_1", now, body), []byte(`{"event":"altered"}`), 0); !errors.Is(err, webhook.ErrInvalidSignature) {
		t.Errorf("an altered body: %v, want ErrInvalidSignature", err)
	}
	other, _ := webhook.NewSecret()
	if err := webhook.Verify(other, headers(t, secret, "msg_1", now, body), body, 0); !errors.Is(err, webhook.ErrInvalidSignature) {
		t.Errorf("another secret: %v, want ErrInvalidSignature", err)
	}
	if err := webhook.Verify(secret, headers(t, secret, "msg_1", now.Add(-time.Hour), body), body, 0); !errors.Is(err, webhook.ErrTimestamp) {
		t.Errorf("an hour-old message, a possible replay: %v, want ErrTimestamp", err)
	}
	// A sender rotating its secret signs with both; either matches.
	rotating := headers(t, secret, "msg_1", now, body)
	oldSignature, _ := webhook.Sign(other, "msg_1", now, body)
	rotating.Set(webhook.HeaderSignature, oldSignature+" "+rotating.Get(webhook.HeaderSignature))
	if err := webhook.Verify(secret, rotating, body, 0); err != nil {
		t.Errorf("one of two signatures matching: %v", err)
	}
	if err := webhook.Verify(secret, http.Header{}, body, 0); !errors.Is(err, webhook.ErrMissingHeaders) {
		t.Errorf("no headers: %v, want ErrMissingHeaders", err)
	}
	if _, err := webhook.Sign("not-a-secret", "msg_1", now, body); !errors.Is(err, webhook.ErrInvalidSecret) {
		t.Errorf("a malformed secret: %v, want ErrInvalidSecret", err)
	}
}

// What the receiver gets is a signed request it can verify, and the
// Result says whether trying again could help.
func TestSend(t *testing.T) {
	secret, _ := webhook.NewSecret()
	status := http.StatusOK
	var verified error
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		verified = webhook.Verify(secret, r.Header, body, 0)
		w.WriteHeader(status)
		_, _ = w.Write([]byte("thanks"))
	}))
	defer server.Close()
	sender := webhook.Sender{AllowHTTP: true, AllowPrivateNetworks: true}
	message := webhook.Message{ID: "msg_1", Body: []byte(`{"ok":true}`)}

	result, err := sender.Send(context.Background(), server.URL, secret, message)
	if err != nil || !result.OK() || result.Retryable || result.Response != "thanks" {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	if verified != nil {
		t.Errorf("the receiver could not verify the request: %v", verified)
	}
	for code, retryable := range map[int]bool{500: true, 503: true, 429: true, 408: true, 400: false, 404: false, 410: false} {
		status = code
		result, err := sender.Send(context.Background(), server.URL, secret, message)
		if err != nil || result.StatusCode != code || result.Retryable != retryable {
			t.Errorf("%d: result = %+v, err = %v; want retryable %v", code, result, err, retryable)
		}
	}
}

// Endpoints are typed in by users, so by default one may not reach the
// application's own network: not by an address, and not by a name that
// resolves to one.
func TestSendRefusesPrivateAddresses(t *testing.T) {
	reached := false
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer server.Close()
	secret, _ := webhook.NewSecret()
	sender := webhook.Sender{AllowHTTP: true}
	message := webhook.Message{ID: "msg_1", Body: []byte(`{}`)}

	for _, endpoint := range []string{server.URL, strings.Replace(server.URL, "127.0.0.1", "localhost", 1)} {
		if _, err := sender.Send(context.Background(), endpoint, secret, message); !errors.Is(err, webhook.ErrForbiddenAddress) {
			t.Errorf("%s: err = %v, want ErrForbiddenAddress", endpoint, err)
		}
	}
	if reached {
		t.Error("the private server was reached")
	}
	for _, endpoint := range []string{"http://10.0.0.5/hook", "http://169.254.169.254/latest/meta-data", "http://[::1]/", "http://100.64.1.1/"} {
		if err := sender.ValidateURL(endpoint); !errors.Is(err, webhook.ErrForbiddenAddress) {
			t.Errorf("%s: %v, want ErrForbiddenAddress", endpoint, err)
		}
	}
}

func TestValidateURL(t *testing.T) {
	sender := webhook.Sender{}
	for endpoint, want := range map[string]error{
		"https://hooks.example.com/featureshark": nil,
		"http://hooks.example.com/featureshark":  webhook.ErrInvalidURL,
		"ftp://hooks.example.com":                webhook.ErrInvalidURL,
		"/relative":                              webhook.ErrInvalidURL,
		"https://localhost/hook":                 webhook.ErrForbiddenAddress,
		"https://LOCALHOST./hook":                webhook.ErrForbiddenAddress,
		"https://api.localhost/hook":             webhook.ErrForbiddenAddress,
	} {
		if err := sender.ValidateURL(endpoint); !errors.Is(err, want) && !(want == nil && err == nil) {
			t.Errorf("%s: %v, want %v", endpoint, err, want)
		}
	}
}
