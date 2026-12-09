package mailgun

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	netmail "net/mail"
	"strings"
	"testing"

	"lemmego.org/mail"
)

func message() *mail.Message {
	m := &mail.Message{
		From:    mail.Address{Name: "Acme", Email: "hello@mg.example.test"},
		To:      []mail.Address{{Email: "ada@example.test"}},
		Cc:      []mail.Address{{Email: "grace@example.test"}},
		Bcc:     []mail.Address{{Email: "audit@example.test"}},
		Subject: "Invoice",
		HTML:    "<p>Attached</p>",
	}
	m.Attach("invoice.pdf", []byte("%PDF"))
	return m
}

type received struct {
	path, user, key string
	to              []string
	mime            *netmail.Message
	raw             string
}

func mailgun(t *testing.T, status int, reply string) (string, chan received) {
	t.Helper()
	got := make(chan received, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, key, _ := r.BasicAuth()
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("not a multipart form: %v", err)
		}
		file, _, err := r.FormFile("message")
		if err != nil {
			t.Fatalf("no message file: %v", err)
		}
		raw, _ := io.ReadAll(file)
		parsed, err := netmail.ReadMessage(strings.NewReader(string(raw)))
		if err != nil {
			t.Errorf("the MIME does not parse: %v", err)
		}
		got <- received{path: r.URL.Path, user: user, key: key, to: r.MultipartForm.Value["to"], mime: parsed, raw: string(raw)}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/", got
}

func TestSendPostsTheRawMIMEAndTheEnvelope(t *testing.T) {
	endpoint, got := mailgun(t, 200, `{"id":"<20261209.1@mg.example.test>","message":"Queued. Thank you."}`)
	var sentID string
	transport := New(Config{Domain: "mg.example.test", APIKey: "key-123", Endpoint: endpoint,
		OnSent: func(_ context.Context, _ *mail.Message, id string) { sentID = id }})

	m := message()
	if err := transport.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	r := <-got
	if r.path != "/v3/mg.example.test/messages.mime" {
		t.Errorf("path = %s", r.path)
	}
	if r.user != "api" || r.key != "key-123" {
		t.Errorf("basic auth = %s:%s", r.user, r.key)
	}
	if strings.Join(r.to, ",") != "ada@example.test,grace@example.test,audit@example.test" {
		t.Errorf("envelope = %v; Bcc is delivered only through it", r.to)
	}
	if r.mime.Header.Get("Message-Id") != "<"+m.MessageID+">" {
		t.Errorf("Message-ID = %q, want the message's own", r.mime.Header.Get("Message-Id"))
	}
	if strings.Contains(r.raw, "audit@example.test") {
		t.Error("a Bcc recipient was written into the MIME")
	}
	if !strings.Contains(r.raw, "filename=invoice.pdf") {
		t.Error("the attachment is missing from the MIME")
	}
	if sentID != "20261209.1@mg.example.test" {
		t.Errorf("OnSent got %q", sentID)
	}
}

func TestSendWithoutOnSent(t *testing.T) {
	endpoint, got := mailgun(t, 200, `{"id":"<x@y>"}`)
	if err := New(Config{Domain: "d.test", APIKey: "k", Endpoint: endpoint}).Send(context.Background(), message()); err != nil {
		t.Fatal(err)
	}
	<-got
}

func TestRefusalsAreClassified(t *testing.T) {
	for _, test := range []struct {
		status    int
		permanent bool
	}{
		{400, true}, {413, true},
		{401, false}, {404, false}, {429, false}, {500, false},
	} {
		endpoint, got := mailgun(t, test.status, `{"message":"no"}`)
		err := New(Config{Domain: "d.test", APIKey: "k", Endpoint: endpoint}).Send(context.Background(), message())
		<-got
		var refused *mail.APIError
		if !errors.As(err, &refused) || refused.Provider != Provider || refused.Message != "no" || refused.Status != test.status {
			t.Fatalf("%d: Send() = %v", test.status, err)
		}
		if mail.IsPermanent(err) != test.permanent {
			t.Errorf("%d: IsPermanent = %v", test.status, !test.permanent)
		}
	}
}

func TestNothingIsSentWithoutConfigurationOrAValidMessage(t *testing.T) {
	for _, cfg := range []Config{{APIKey: "k"}, {Domain: "d.test"}} {
		if err := New(cfg).Send(context.Background(), message()); !errors.Is(err, ErrNotConfigured) {
			t.Errorf("Send() with %+v = %v", cfg, err)
		}
	}
	m := message()
	m.Subject = ""
	if err := New(Config{Domain: "d.test", APIKey: "k", Endpoint: "http://127.0.0.1:1"}).Send(context.Background(), m); !errors.Is(err, mail.ErrNoSubject) {
		t.Errorf("Send(invalid) = %v", err)
	}
}

func TestNewDefaults(t *testing.T) {
	transport := New(Config{})
	if transport.cfg.Endpoint != DefaultEndpoint || transport.cfg.Client == nil || transport.cfg.Client.Timeout == 0 {
		t.Fatalf("defaults = %+v", transport.cfg)
	}
}
