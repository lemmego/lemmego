// Package mailgun delivers mail through Mailgun's HTTP API.
//
// It sends the message as raw MIME, encoded by mail itself, rather than as
// Mailgun's form fields. The message that arrives is therefore byte for byte
// the one SMTP would have sent — same structure, same Message-ID, same
// absence of a Bcc header — and switching between the two transports changes
// how a message travels and nothing about what it is.
//
//	import _ "lemmego.org/mail/mailgun"
//
//	MAIL_MAILER=mailgun MAILGUN_DOMAIN=mg.example.com MAILGUN_SECRET=…
//
// Use it where outbound SMTP is blocked: it needs nothing but HTTPS.
package mailgun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"

	"lemmego.org/mail"
	"lemmego.org/mail/internal/httpapi"
)

// Provider is the name a *mail.APIError from this package carries.
const Provider = "mailgun"

// DefaultEndpoint is Mailgun's US region. Accounts in the EU region use
// https://api.eu.mailgun.net, and a key for one region is refused by the
// other.
const DefaultEndpoint = "https://api.mailgun.net"

// Config describes the account.
type Config struct {
	// Domain is the sending domain, as configured in Mailgun.
	Domain string
	// APIKey is the account's private API key.
	APIKey string
	// Endpoint defaults to DefaultEndpoint.
	Endpoint string
	// Client defaults to one with a 30-second timeout.
	Client *http.Client
	// OnSent is called with Mailgun's id for each accepted message. Mailgun
	// keeps the message's own Message-ID, so this is rarely needed — but it
	// is the id Mailgun's logs and events API are searched by.
	OnSent func(ctx context.Context, m *mail.Message, id string)
}

// ErrNotConfigured means the transport has no domain or no key.
var ErrNotConfigured = errors.New("mailgun: Domain and APIKey are both required")

// Transport sends through Mailgun.
type Transport struct{ cfg Config }

// init registers this transport as MAIL_MAILER=mailgun, built from the
// resolved *mail.Config.
func init() {
	mail.RegisterTransport("mailgun", func(cfg *mail.Config) (mail.Transport, error) {
		return New(Config{
			Domain:   cfg.Mailgun.Domain,
			APIKey:   cfg.Mailgun.Secret,
			Endpoint: cfg.Mailgun.Endpoint,
		}), nil
	})
}

// New returns a Mailgun transport.
func New(cfg Config) *Transport {
	if cfg.Endpoint == "" {
		cfg.Endpoint = DefaultEndpoint
	}
	cfg.Endpoint = strings.TrimRight(cfg.Endpoint, "/")
	if cfg.Client == nil {
		cfg.Client = httpapi.DefaultClient()
	}
	return &Transport{cfg: cfg}
}

// Send delivers the message.
//
// The envelope is sent alongside the MIME as the "to" fields, which is what
// delivers Bcc: those recipients are in no header, so Mailgun could not find
// them in the message.
func (t *Transport) Send(ctx context.Context, m *mail.Message) error {
	if t.cfg.Domain == "" || t.cfg.APIKey == "" {
		return ErrNotConfigured
	}
	if err := m.Validate(); err != nil {
		return err
	}
	m.EnsureMessageID()

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, recipient := range m.Recipients() {
		_ = form.WriteField("to", recipient)
	}
	// Into a buffer, and the message is already valid, so none of these
	// writes can fail.
	part, _ := form.CreateFormFile("message", "message.mime")
	_, _ = m.WriteTo(part)
	_ = form.Close()

	header := http.Header{}
	header.Set("Authorization", httpapi.Basic("api", t.cfg.APIKey))

	var reply struct {
		ID string `json:"id"`
	}
	err := httpapi.Post(ctx, httpapi.Request{
		Provider:    Provider,
		URL:         t.cfg.Endpoint + "/v3/" + url.PathEscape(t.cfg.Domain) + "/messages.mime",
		ContentType: form.FormDataContentType(),
		Body:        body.Bytes(),
		Header:      header,
		Client:      t.cfg.Client,
	}, &reply, refusal)
	if err != nil {
		return err
	}
	if t.cfg.OnSent != nil {
		t.cfg.OnSent(ctx, m, strings.Trim(reply.ID, "<>"))
	}
	return nil
}

// refusal reads Mailgun's {"message": "..."} reply.
func refusal(status int, body []byte) (string, string, bool) {
	var reply struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &reply)
	return "", reply.Message, httpapi.PermanentStatus(status)
}
