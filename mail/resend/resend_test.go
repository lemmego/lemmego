package resend

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lemmego.org/mail"
)

func message() *mail.Message {
	m := &mail.Message{
		From:    mail.Address{Name: "Acme", Email: "hello@acme.test"},
		To:      []mail.Address{{Email: "ada@example.test"}},
		Cc:      []mail.Address{{Email: "grace@example.test"}},
		Bcc:     []mail.Address{{Email: "audit@acme.test"}},
		ReplyTo: []mail.Address{{Email: "billing@acme.test"}},
		Subject: "Invoice",
		HTML:    `<img src="cid:logo.png">`,
		Text:    "Attached",
		Headers: map[string]string{"X-Entity-Ref-ID": "inv-42"},
	}
	m.Attach("invoice.pdf", []byte("%PDF"))
	m.Embed("logo.png", []byte("\x89PNG\r\n\x1a\n"))
	return m
}

type request struct {
	path, auth, idempotency string
	raw                     map[string]any
	email                   email
}

func resend(t *testing.T, status int, reply string) (string, chan request) {
	t.Helper()
	got := make(chan request, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var e email
		var raw map[string]any
		if err := json.Unmarshal(body, &e); err != nil {
			t.Errorf("not JSON: %v", err)
		}
		_ = json.Unmarshal(body, &raw)
		got <- request{path: r.URL.Path, auth: r.Header.Get("Authorization"),
			idempotency: r.Header.Get("Idempotency-Key"), raw: raw, email: e}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/", got
}

func TestSendTranslatesTheMessage(t *testing.T) {
	endpoint, got := resend(t, 200, `{"id":"49a3999c-0ce1-4ea6-ab68-afcd6dc2e794"}`)
	var sentID string
	transport := New(Config{APIKey: "re_123", Endpoint: endpoint,
		OnSent: func(_ context.Context, _ *mail.Message, id string) { sentID = id }})

	m := message()
	if err := transport.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	r := <-got
	e := r.email
	if r.path != "/emails" || r.auth != "Bearer re_123" {
		t.Errorf("request = %s, auth %q", r.path, r.auth)
	}
	if r.idempotency != m.MessageID {
		t.Errorf("Idempotency-Key = %q, want the Message-ID so a retry is not a duplicate", r.idempotency)
	}
	if e.From != `"Acme" <hello@acme.test>` || e.Subject != "Invoice" || e.HTML != m.HTML || e.Text != "Attached" {
		t.Errorf("email = %+v", e)
	}
	for field, pair := range map[string][2][]string{
		"to": {e.To, {"ada@example.test"}}, "cc": {e.Cc, {"grace@example.test"}},
		"bcc": {e.Bcc, {"audit@acme.test"}}, "reply_to": {e.ReplyTo, {"billing@acme.test"}},
	} {
		if strings.Join(pair[0], ",") != strings.Join(pair[1], ",") {
			t.Errorf("%s = %v", field, pair[0])
		}
	}
	if e.Headers["Message-ID"] != "<"+m.MessageID+">" || e.Headers["X-Entity-Ref-ID"] != "inv-42" {
		t.Errorf("headers = %v", e.Headers)
	}
	pdf, logo := e.Attachments[0], e.Attachments[1]
	if data, _ := base64.StdEncoding.DecodeString(pdf.Content); pdf.Filename != "invoice.pdf" ||
		string(data) != "%PDF" || pdf.ContentType != "application/pdf" || pdf.ContentID != "" {
		t.Errorf("attachment = %+v", pdf)
	}
	if logo.ContentID != "logo.png" {
		t.Errorf("inline attachment = %+v", logo)
	}
	// Optional fields are left out, not sent empty.
	if _, ok := r.raw["attachments"].([]any)[0].(map[string]any)["content_id"]; ok {
		t.Error("an empty content_id was sent")
	}
	if sentID != "49a3999c-0ce1-4ea6-ab68-afcd6dc2e794" {
		t.Errorf("OnSent got %q", sentID)
	}
}

// Resend requires "to"; a Bcc-only message is addressed to its sender.
func TestABccOnlyMessageIsAddressedToTheSender(t *testing.T) {
	endpoint, got := resend(t, 200, `{"id":"x"}`)
	m := message()
	m.To, m.Cc, m.ReplyTo = nil, nil, nil
	if err := New(Config{APIKey: "k", Endpoint: endpoint}).Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	r := <-got
	if strings.Join(r.email.To, ",") != `"Acme" <hello@acme.test>` {
		t.Errorf("to = %v", r.email.To)
	}
	if _, ok := r.raw["cc"]; ok {
		t.Error("an empty cc list was sent")
	}
}

func TestRefusalsAreClassified(t *testing.T) {
	for _, test := range []struct {
		name      string
		status    int
		reply     string
		permanent bool
	}{
		{"validation", 422, `{"statusCode":422,"name":"validation_error","message":"Invalid to field."}`, true},
		{"unverified domain", 422, `{"statusCode":422,"name":"validation_error","message":"The acme.test domain is not verified."}`, false},
		{"bad key", 403, `{"statusCode":403,"name":"invalid_api_key","message":"API key is invalid"}`, false},
		{"rate limited", 429, `{"statusCode":429,"name":"rate_limit_exceeded","message":"Too many requests"}`, false},
		{"server", 500, `{"statusCode":500,"name":"application_error","message":"oops"}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint, got := resend(t, test.status, test.reply)
			err := New(Config{APIKey: "k", Endpoint: endpoint}).Send(context.Background(), message())
			<-got
			var refused *mail.APIError
			if !errors.As(err, &refused) || refused.Provider != Provider || refused.Code == "" {
				t.Fatalf("Send() = %#v", err)
			}
			if mail.IsPermanent(err) != test.permanent {
				t.Errorf("IsPermanent = %v, want %v", !test.permanent, test.permanent)
			}
		})
	}
}

func TestNothingIsSentWithoutAKeyOrAValidMessage(t *testing.T) {
	if err := New(Config{}).Send(context.Background(), message()); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("Send() without a key = %v", err)
	}
	m := message()
	m.HTML, m.Text = "", ""
	if err := New(Config{APIKey: "k", Endpoint: "http://127.0.0.1:1"}).Send(context.Background(), m); !errors.Is(err, mail.ErrNoBody) {
		t.Errorf("Send(invalid) = %v", err)
	}
}

func TestNewDefaults(t *testing.T) {
	transport := New(Config{})
	if transport.cfg.Endpoint != DefaultEndpoint || transport.cfg.Client == nil {
		t.Fatalf("defaults = %+v", transport.cfg)
	}
}
