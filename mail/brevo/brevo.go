// Package brevo sends mail through Brevo's transactional email API, for a
// host that blocks outbound SMTP or an application that wants Brevo's own
// message id and tags for its delivery webhooks.
//
// Tags are read from the message's X-Mailin-Tag header (comma separated),
// the header Brevo's SMTP relay reads, so a mailable that tags itself works
// unchanged over either transport; the header itself is not sent.
package brevo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"lemmego.org/mail"
	"lemmego.org/mail/internal/httpapi"
)

// Provider names this transport in errors.
const Provider = "brevo"

// DefaultEndpoint is Brevo's API.
const DefaultEndpoint = "https://api.brevo.com"

// TagHeader is the header tags are read from.
const TagHeader = "X-Mailin-Tag"

// Config configures the transport.
type Config struct {
	// APIKey is a Brevo API key (v3).
	APIKey string

	// Endpoint overrides DefaultEndpoint, for a test server.
	Endpoint string

	// Client defaults to one with a 30 second timeout.
	Client *http.Client

	// OnSent, when set, receives Brevo's message id for each accepted
	// message — what its webhooks name the message by.
	OnSent func(ctx context.Context, m *mail.Message, id string)
}

// ErrNotConfigured means no API key was given.
var ErrNotConfigured = errors.New("brevo: APIKey is required")

// Transport sends mail.Message values through Brevo.
type Transport struct{ cfg Config }

// init registers this transport as MAIL_MAILER=brevo, built from the
// resolved *mail.Config.
func init() {
	mail.RegisterTransport("brevo", func(cfg *mail.Config) (mail.Transport, error) {
		return New(Config{APIKey: cfg.Brevo.APIKey}), nil
	})
}

// New returns a Transport.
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

type contact struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type attachment struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type email struct {
	Sender      contact           `json:"sender"`
	To          []contact         `json:"to"`
	Cc          []contact         `json:"cc,omitempty"`
	Bcc         []contact         `json:"bcc,omitempty"`
	ReplyTo     *contact          `json:"replyTo,omitempty"`
	Subject     string            `json:"subject"`
	HTMLContent string            `json:"htmlContent,omitempty"`
	TextContent string            `json:"textContent,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Tags        []string          `json:"tags,omitempty"`
	Attachment  []attachment      `json:"attachment,omitempty"`
}

// Send delivers m. A refusal is a *mail.APIError, marked permanent when
// retrying cannot help.
func (t *Transport) Send(ctx context.Context, m *mail.Message) error {
	if t.cfg.APIKey == "" {
		return ErrNotConfigured
	}
	if err := m.Validate(); err != nil {
		return err
	}
	m.EnsureMessageID()
	body, _ := json.Marshal(payload(m))
	header := http.Header{}
	header.Set("api-key", t.cfg.APIKey)
	header.Set("Accept", "application/json")
	var reply struct {
		MessageID string `json:"messageId"`
	}
	err := httpapi.Post(ctx, httpapi.Request{Provider: Provider, URL: t.cfg.Endpoint + "/v3/smtp/email",
		ContentType: "application/json", Body: body, Header: header, Client: t.cfg.Client}, &reply, refusal)
	if err != nil {
		return err
	}
	if t.cfg.OnSent != nil {
		t.cfg.OnSent(ctx, m, reply.MessageID)
	}
	return nil
}

func payload(m *mail.Message) email {
	out := email{Sender: toContact(m.From), To: contacts(m.To), Cc: contacts(m.Cc), Bcc: contacts(m.Bcc), Subject: m.Subject,
		HTMLContent: m.HTML, TextContent: m.Text, Headers: map[string]string{"Message-Id": "<" + m.MessageID + ">"}}
	if len(out.To) == 0 {
		out.To = []contact{toContact(m.From)}
	}
	if len(m.ReplyTo) > 0 {
		reply := toContact(m.ReplyTo[0])
		out.ReplyTo = &reply
	}
	for key, value := range m.Headers {
		if strings.EqualFold(key, TagHeader) {
			out.Tags = append(out.Tags, splitTags(value)...)
			continue
		}
		out.Headers[key] = value
	}
	for _, a := range m.Attachments {
		out.Attachment = append(out.Attachment, attachment{Name: a.Filename, Content: base64.StdEncoding.EncodeToString(a.Data)})
	}
	return out
}

func splitTags(value string) []string {
	var tags []string
	for _, tag := range strings.Split(value, ",") {
		if tag = strings.TrimSpace(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags
}

func toContact(a mail.Address) contact { return contact{Email: a.Email, Name: a.Name} }

func contacts(list []mail.Address) []contact {
	out := make([]contact, 0, len(list))
	for _, address := range list {
		out = append(out, toContact(address))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func refusal(status int, body []byte) (string, string, bool) {
	var reply struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &reply)
	return reply.Code, reply.Message, httpapi.PermanentStatus(status)
}
