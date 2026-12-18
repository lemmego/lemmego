// Package postmark delivers mail through Postmark's HTTP API.
//
//	import _ "lemmego.org/mail/postmark"
//
//	MAIL_MAILER=postmark POSTMARK_TOKEN=…
//
// Postmark takes a message as fields rather than as MIME, so this translates:
// the bodies, the recipients, the custom headers and the Message-ID become
// fields, and the attachments become base64 entries. Postmark assigns its own
// id, which its webhooks name — OnSent hands it over to be stored.
package postmark

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"lemmego.org/mail"
	"lemmego.org/mail/internal/httpapi"
)

// Provider is the name a *mail.APIError from this package carries.
const Provider = "postmark"

// DefaultEndpoint is Postmark's API.
const DefaultEndpoint = "https://api.postmarkapp.com"

// Config describes the server.
type Config struct {
	// ServerToken is the Postmark server's API token.
	ServerToken string
	// MessageStream selects the stream, which Postmark defaults to
	// "outbound" — its transactional stream. Broadcast mail belongs on a
	// broadcast stream, or it is counted against the transactional
	// stream's reputation.
	MessageStream string
	// Endpoint defaults to DefaultEndpoint.
	Endpoint string
	// Client defaults to one with a 30-second timeout.
	Client *http.Client
	// OnSent is called with Postmark's MessageID for each accepted message.
	// Postmark's bounce and delivery webhooks name that id rather than the
	// message's own Message-ID, so this is where to store it.
	OnSent func(ctx context.Context, m *mail.Message, id string)
}

// ErrNotConfigured means the transport has no server token.
var ErrNotConfigured = errors.New("postmark: ServerToken is required")

// Transport sends through Postmark.
type Transport struct{ cfg Config }

// init registers this transport as MAIL_MAILER=postmark, built from the
// resolved *mail.Config.
func init() {
	mail.RegisterTransport("postmark", func(cfg *mail.Config) (mail.Transport, error) {
		return New(Config{
			ServerToken:   cfg.Postmark.Token,
			MessageStream: cfg.Postmark.MessageStream,
		}), nil
	})
}

// New returns a Postmark transport.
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

type header struct {
	Name  string `json:"Name"`
	Value string `json:"Value"`
}

type attachment struct {
	Name        string `json:"Name"`
	Content     string `json:"Content"`
	ContentType string `json:"ContentType"`
	ContentID   string `json:"ContentID,omitempty"`
}

type email struct {
	From          string       `json:"From"`
	To            string       `json:"To"`
	Cc            string       `json:"Cc,omitempty"`
	Bcc           string       `json:"Bcc,omitempty"`
	ReplyTo       string       `json:"ReplyTo,omitempty"`
	Subject       string       `json:"Subject"`
	HTMLBody      string       `json:"HtmlBody,omitempty"`
	TextBody      string       `json:"TextBody,omitempty"`
	Headers       []header     `json:"Headers,omitempty"`
	Attachments   []attachment `json:"Attachments,omitempty"`
	MessageStream string       `json:"MessageStream,omitempty"`
}

// Send delivers the message.
func (t *Transport) Send(ctx context.Context, m *mail.Message) error {
	if t.cfg.ServerToken == "" {
		return ErrNotConfigured
	}
	if err := m.Validate(); err != nil {
		return err
	}
	m.EnsureMessageID()

	payload := email{
		From:          m.From.String(),
		To:            join(visibleTo(m)),
		Cc:            join(m.Cc),
		Bcc:           join(m.Bcc),
		ReplyTo:       join(m.ReplyTo),
		Subject:       m.Subject,
		HTMLBody:      m.HTML,
		TextBody:      m.Text,
		MessageStream: t.cfg.MessageStream,
		Headers:       []header{{Name: "Message-ID", Value: "<" + m.MessageID + ">"}},
	}
	names := make([]string, 0, len(m.Headers))
	for name := range m.Headers {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		payload.Headers = append(payload.Headers, header{Name: name, Value: m.Headers[name]})
	}
	for _, a := range m.Attachments {
		entry := attachment{
			Name:        a.Filename,
			Content:     base64.StdEncoding.EncodeToString(a.Data),
			ContentType: a.MediaType(),
		}
		if a.Inline() {
			// Postmark spells an inline part's id as the URL the body uses.
			entry.ContentID = "cid:" + a.ContentID
		}
		payload.Attachments = append(payload.Attachments, entry)
	}
	body, _ := json.Marshal(payload)

	header := http.Header{}
	header.Set("X-Postmark-Server-Token", t.cfg.ServerToken)

	var reply struct {
		MessageID string `json:"MessageID"`
	}
	err := httpapi.Post(ctx, httpapi.Request{
		Provider:    Provider,
		URL:         t.cfg.Endpoint + "/email",
		ContentType: "application/json",
		Body:        body,
		Header:      header,
		Client:      t.cfg.Client,
	}, &reply, refusal)
	if err != nil {
		return err
	}
	if t.cfg.OnSent != nil {
		t.cfg.OnSent(ctx, m, reply.MessageID)
	}
	return nil
}

// permanentCodes are Postmark's error codes for a message that will be
// refused however often it is sent: 300, an invalid request (a malformed
// address, a missing body), and 406, an inactive recipient — an address that
// has hard-bounced or complained before, which Postmark will not mail again.
//
// Most of Postmark's other 422 codes are about the account — an unconfirmed
// sender signature, a suspended server — and once someone fixes the account
// the queued message should go out, so they are not permanent even though
// they arrive with the same status as the ones that are.
var permanentCodes = map[int]bool{300: true, 406: true}

// refusal reads Postmark's {"ErrorCode": n, "Message": "..."} reply.
func refusal(status int, body []byte) (string, string, bool) {
	var reply struct {
		ErrorCode int    `json:"ErrorCode"`
		Message   string `json:"Message"`
	}
	if err := json.Unmarshal(body, &reply); err != nil || reply.ErrorCode == 0 {
		return "", reply.Message, status == http.StatusRequestEntityTooLarge
	}
	return strconv.Itoa(reply.ErrorCode), reply.Message, permanentCodes[reply.ErrorCode]
}

func join(addresses []mail.Address) string {
	parts := make([]string, 0, len(addresses))
	for _, address := range addresses {
		parts = append(parts, address.String())
	}
	return strings.Join(parts, ", ")
}

// visibleTo is the message's To, or its sender when it has none.
//
// Postmark requires a To, and a message whose recipients are all blind has
// none. Addressing it to the sender is what a mail client does with such a
// message, and keeps the blind recipients blind.
func visibleTo(m *mail.Message) []mail.Address {
	if len(m.To) == 0 {
		return []mail.Address{m.From}
	}
	return m.To
}
