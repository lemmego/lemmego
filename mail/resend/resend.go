// Package resend delivers mail through Resend's HTTP API.
//
//	import _ "lemmego.org/mail/resend"
//
//	MAIL_MAILER=resend RESEND_KEY=…
//
// Resend takes a message as JSON fields, so this translates: bodies,
// recipients, custom headers and the Message-ID become fields, attachments
// become base64 entries. Resend assigns its own id, which its webhooks name
// — OnSent hands it over to be stored.
package resend

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"

	"lemmego.org/mail"
	"lemmego.org/mail/internal/httpapi"
)

// Provider is the name a *mail.APIError from this package carries.
const Provider = "resend"

// DefaultEndpoint is Resend's API.
const DefaultEndpoint = "https://api.resend.com"

// Config describes the account.
type Config struct {
	// APIKey is a Resend API key with sending access.
	APIKey string
	// Endpoint defaults to DefaultEndpoint.
	Endpoint string
	// Client defaults to one with a 30-second timeout.
	Client *http.Client
	// OnSent is called with Resend's id for each accepted message. Resend's
	// webhooks name that id rather than the message's own Message-ID, so
	// this is where to store it.
	OnSent func(ctx context.Context, m *mail.Message, id string)
}

// ErrNotConfigured means the transport has no API key.
var ErrNotConfigured = errors.New("resend: APIKey is required")

// Transport sends through Resend.
type Transport struct{ cfg Config }

// init registers this transport as MAIL_MAILER=resend, built from the
// resolved *mail.Config.
func init() {
	mail.RegisterTransport("resend", func(cfg *mail.Config) (mail.Transport, error) {
		return New(Config{APIKey: cfg.Resend.Key}), nil
	})
}

// New returns a Resend transport.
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

type attachment struct {
	Filename    string `json:"filename"`
	Content     string `json:"content"`
	ContentType string `json:"content_type,omitempty"`
	ContentID   string `json:"content_id,omitempty"`
}

type email struct {
	From        string            `json:"from"`
	To          []string          `json:"to"`
	Cc          []string          `json:"cc,omitempty"`
	Bcc         []string          `json:"bcc,omitempty"`
	ReplyTo     []string          `json:"reply_to,omitempty"`
	Subject     string            `json:"subject"`
	HTML        string            `json:"html,omitempty"`
	Text        string            `json:"text,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Attachments []attachment      `json:"attachments,omitempty"`
}

// Send delivers the message.
//
// The Message-ID doubles as Resend's idempotency key. A queued message keeps
// its id across retries, so an attempt that reached Resend but whose reply
// was lost — a timeout after acceptance — is recognised on the retry instead
// of delivered twice. That is the duplicate SMTP has no way to prevent.
func (t *Transport) Send(ctx context.Context, m *mail.Message) error {
	if t.cfg.APIKey == "" {
		return ErrNotConfigured
	}
	if err := m.Validate(); err != nil {
		return err
	}
	m.EnsureMessageID()

	payload := email{
		From:    m.From.String(),
		To:      addresses(visibleTo(m)),
		Cc:      addresses(m.Cc),
		Bcc:     addresses(m.Bcc),
		ReplyTo: addresses(m.ReplyTo),
		Subject: m.Subject,
		HTML:    m.HTML,
		Text:    m.Text,
		Headers: map[string]string{"Message-ID": "<" + m.MessageID + ">"},
	}
	maps.Copy(payload.Headers, m.Headers)
	for _, a := range m.Attachments {
		payload.Attachments = append(payload.Attachments, attachment{
			Filename:    a.Filename,
			Content:     base64.StdEncoding.EncodeToString(a.Data),
			ContentType: a.MediaType(),
			ContentID:   a.ContentID,
		})
	}
	body, _ := json.Marshal(payload)

	header := http.Header{}
	header.Set("Authorization", "Bearer "+t.cfg.APIKey)
	header.Set("Idempotency-Key", m.MessageID)

	var reply struct {
		ID string `json:"id"`
	}
	err := httpapi.Post(ctx, httpapi.Request{
		Provider:    Provider,
		URL:         t.cfg.Endpoint + "/emails",
		ContentType: "application/json",
		Body:        body,
		Header:      header,
		Client:      t.cfg.Client,
	}, &reply, refusal)
	if err != nil {
		return err
	}
	if t.cfg.OnSent != nil {
		t.cfg.OnSent(ctx, m, reply.ID)
	}
	return nil
}

// refusal reads Resend's {"name": "...", "message": "..."} reply.
//
// The status decides, as it does for every provider, with one exception: a
// 422 is not permanent when Resend names it as being about the account
// rather than the message. Resend uses 422 for an unverified sending domain
// too, and once the domain is verified the queued message should go out.
func refusal(status int, body []byte) (string, string, bool) {
	var reply struct {
		Name    string `json:"name"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &reply)
	permanent := httpapi.PermanentStatus(status)
	if strings.Contains(strings.ToLower(reply.Message), "domain is not verified") {
		permanent = false
	}
	return reply.Name, reply.Message, permanent
}

func addresses(list []mail.Address) []string {
	if len(list) == 0 {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, address := range list {
		out = append(out, address.String())
	}
	return out
}

// visibleTo is the message's To, or its sender when it has none.
//
// Resend requires a To, and a message whose recipients are all blind has
// none. Addressing it to the sender is what a mail client does with such a
// message, and keeps the blind recipients blind.
func visibleTo(m *mail.Message) []mail.Address {
	if len(m.To) == 0 {
		return []mail.Address{m.From}
	}
	return m.To
}
