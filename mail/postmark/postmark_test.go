package postmark

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/mail"
)

func message() *mail.Message {
	m := &mail.Message{
		From:    mail.Address{Name: "Acme", Email: "hello@acme.test"},
		To:      []mail.Address{{Name: "Ada", Email: "ada@example.test"}, {Email: "linus@example.test"}},
		Cc:      []mail.Address{{Email: "grace@example.test"}},
		Bcc:     []mail.Address{{Email: "audit@acme.test"}},
		ReplyTo: []mail.Address{{Email: "billing@acme.test"}},
		Subject: "Invoice",
		HTML:    `<img src="cid:logo.png">`,
		Text:    "Attached",
		Headers: map[string]string{"X-B": "2", "X-A": "1"},
	}
	m.Attach("invoice.pdf", []byte("%PDF"))
	m.Embed("logo.png", []byte("\x89PNG\r\n\x1a\n"))
	return m
}

type request struct {
	path, token string
	email       email
}

func postmark(t *testing.T, status int, reply string) (string, chan request) {
	t.Helper()
	got := make(chan request, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e email
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &e); err != nil {
			t.Errorf("not JSON: %v", err)
		}
		got <- request{path: r.URL.Path, token: r.Header.Get("X-Postmark-Server-Token"), email: e}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/", got
}

func TestSendTranslatesTheMessage(t *testing.T) {
	endpoint, got := postmark(t, 200, `{"ErrorCode":0,"Message":"OK","MessageID":"b7bc2f4a-e38e-4336-af7d-e6c392c2f817"}`)
	var sentID string
	transport := New(Config{ServerToken: "token", MessageStream: "outbound", Endpoint: endpoint,
		OnSent: func(_ context.Context, _ *mail.Message, id string) { sentID = id }})

	m := message()
	if err := transport.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	r := <-got
	e := r.email
	if r.path != "/email" || r.token != "token" {
		t.Errorf("request = %s with token %q", r.path, r.token)
	}
	for field, pair := range map[string][2]string{
		"From":          {e.From, `"Acme" <hello@acme.test>`},
		"To":            {e.To, `"Ada" <ada@example.test>, linus@example.test`},
		"Cc":            {e.Cc, "grace@example.test"},
		"Bcc":           {e.Bcc, "audit@acme.test"},
		"ReplyTo":       {e.ReplyTo, "billing@acme.test"},
		"Subject":       {e.Subject, "Invoice"},
		"HtmlBody":      {e.HTMLBody, m.HTML},
		"TextBody":      {e.TextBody, "Attached"},
		"MessageStream": {e.MessageStream, "outbound"},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s = %q, want %q", field, pair[0], pair[1])
		}
	}
	wantHeaders := []header{{"Message-ID", "<" + m.MessageID + ">"}, {"X-A", "1"}, {"X-B", "2"}}
	if len(e.Headers) != 3 || e.Headers[0] != wantHeaders[0] || e.Headers[1] != wantHeaders[1] || e.Headers[2] != wantHeaders[2] {
		t.Errorf("Headers = %+v", e.Headers)
	}
	if len(e.Attachments) != 2 {
		t.Fatalf("Attachments = %+v", e.Attachments)
	}
	pdf, logo := e.Attachments[0], e.Attachments[1]
	if data, _ := base64.StdEncoding.DecodeString(pdf.Content); pdf.Name != "invoice.pdf" || string(data) != "%PDF" ||
		pdf.ContentType != "application/pdf" || pdf.ContentID != "" {
		t.Errorf("attachment = %+v", pdf)
	}
	if logo.ContentID != "cid:logo.png" || logo.ContentType != "image/png" {
		t.Errorf("inline attachment = %+v", logo)
	}
	if sentID != "b7bc2f4a-e38e-4336-af7d-e6c392c2f817" {
		t.Errorf("OnSent got %q", sentID)
	}
}

func TestABccOnlyMessageIsAddressedToTheSender(t *testing.T) {
	endpoint, got := postmark(t, 200, `{}`)
	m := message()
	m.To, m.Cc = nil, nil
	if err := New(Config{ServerToken: "t", Endpoint: endpoint}).Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if e := (<-got).email; e.To != `"Acme" <hello@acme.test>` || e.Bcc != "audit@acme.test" {
		t.Errorf("To = %q, Bcc = %q", e.To, e.Bcc)
	}
}

func TestRefusalsAreClassifiedByPostmarksCode(t *testing.T) {
	for _, test := range []struct {
		name      string
		status    int
		reply     string
		code      string
		permanent bool
	}{
		{"invalid request", 422, `{"ErrorCode":300,"Message":"Invalid 'To' address"}`, "300", true},
		{"inactive recipient", 422, `{"ErrorCode":406,"Message":"You tried to send to recipient(s) that have been marked as inactive."}`, "406", true},
		{"unconfirmed sender signature", 422, `{"ErrorCode":400,"Message":"The 'From' address you supplied is not a Sender Signature."}`, "400", false},
		{"bad token", 401, `{"ErrorCode":10,"Message":"No Account or Server API tokens were supplied."}`, "10", false},
		{"too large, no code", 413, `too large`, "", true},
		{"server error, no code", 500, `{"Message":"oops"}`, "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint, got := postmark(t, test.status, test.reply)
			err := New(Config{ServerToken: "t", Endpoint: endpoint}).Send(context.Background(), message())
			<-got
			var refused *mail.APIError
			if !errors.As(err, &refused) || refused.Provider != Provider || refused.Code != test.code {
				t.Fatalf("Send() = %#v", err)
			}
			if mail.IsPermanent(err) != test.permanent {
				t.Errorf("IsPermanent = %v, want %v", !test.permanent, test.permanent)
			}
		})
	}
}

func TestNothingIsSentWithoutATokenOrAValidMessage(t *testing.T) {
	if err := New(Config{}).Send(context.Background(), message()); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("Send() without a token = %v", err)
	}
	m := message()
	m.From.Email = "nope"
	if err := New(Config{ServerToken: "t", Endpoint: "http://127.0.0.1:1"}).Send(context.Background(), m); !errors.Is(err, mail.ErrBadSender) {
		t.Errorf("Send(invalid) = %v", err)
	}
}

func TestNewDefaults(t *testing.T) {
	transport := New(Config{})
	if transport.cfg.Endpoint != DefaultEndpoint || transport.cfg.Client == nil {
		t.Fatalf("defaults = %+v", transport.cfg)
	}
}
