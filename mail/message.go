// Package mail sends one templated email well.
//
// It is deliberately small. A multi-transport abstraction with bounce
// handling and open tracking is a lot of code to maintain before anything has
// been sent; this sends a rendered message — with CC, BCC and attachments when
// it needs them — over SMTP, queues it through tasker so a slow relay never
// holds a request open, and stops.
//
//	type Welcome struct {
//	    To   mail.Address
//	    Name string
//	}
//
//	func (m Welcome) Build(ctx context.Context, r mail.Renderer) (*mail.Message, error) {
//	    html, text, err := r.Render("welcome", m)
//	    if err != nil {
//	        return nil, err
//	    }
//	    return &mail.Message{
//	        To:      []mail.Address{m.To},
//	        Subject: "Welcome to Productshore",
//	        HTML:    html,
//	        Text:    text,
//	    }, nil
//	}
//
//	mail.Queue(ctx, Welcome{To: mail.Address{Email: user.Email}, Name: user.Name})
package mail

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net/mail"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
)

// Address is one recipient.
type Address struct {
	Name  string
	Email string
}

// String renders the address for a header, encoding a non-ASCII display name
// as RFC 2047 requires. Without that, a name with an accent in it either
// arrives as mojibake or gets the message rejected.
func (a Address) String() string {
	if a.Name == "" {
		return a.Email
	}
	return (&mail.Address{Name: a.Name, Address: a.Email}).String()
}

// Message is a built email, ready to send.
//
// It is plain data on purpose: Queue serialises it into a job payload, so a
// worker needs none of the application's types to deliver it. That includes
// the attachments, which travel inside the payload — fine for an invoice PDF,
// and the reason a message carrying something large should be sent rather
// than queued, or should link to the file instead.
type Message struct {
	From Address
	To   []Address
	// Cc recipients are visible to everyone the message reaches.
	Cc []Address
	// Bcc recipients receive the message without appearing in it. They are
	// envelope recipients only: no header names them, so one Bcc reader
	// cannot learn who the others were.
	Bcc     []Address
	ReplyTo []Address
	Subject string
	HTML    string
	Text    string
	// Headers are written as given, after the ones the message owns. A
	// header this package writes itself — From, To, Subject, Message-ID and
	// the MIME structure — is refused here rather than written twice: two
	// From headers is how a message fails DMARC, and the field is the place
	// to set it.
	Headers     map[string]string
	Attachments []Attachment
	// MessageID is the Message-ID header, without the angle brackets.
	//
	// The mailer assigns one when a message is built, so it is known before
	// the message leaves the process. That is what lets an application store
	// it and match a provider's bounce or complaint webhook back to the
	// message that caused it — the relay's own queue id is not something
	// SMTP hands back to a client.
	MessageID string
}

// Attachment is a file carried by a message.
//
// An attachment with a ContentID is inline: it is part of the HTML body
// rather than a download, referenced from it as src="cid:<ContentID>". That
// is how a logo survives a client that blocks remote images by default,
// which is most of them.
type Attachment struct {
	// Filename is the name the recipient sees.
	Filename string
	// ContentType is inferred from the filename's extension, and then from
	// the content, when it is empty.
	ContentType string
	Data        []byte
	// ContentID marks the attachment inline. See Message.Embed.
	ContentID string
}

// Inline reports whether the attachment belongs to the HTML body.
func (a Attachment) Inline() bool { return a.ContentID != "" }

// Attach adds a file to the message and returns the message, so a Build can
// end with one expression.
func (m *Message) Attach(filename string, data []byte) *Message {
	m.Attachments = append(m.Attachments, Attachment{Filename: filename, Data: data})
	return m
}

// AttachFile reads a file from disk and attaches it under its base name.
//
// It reads now, inside Build, rather than at delivery: a queued message is
// delivered by a worker that may not share this process's disk, so a path is
// not something a payload can carry.
func (m *Message) AttachFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("mail: attaching %s: %w", path, err)
	}
	m.Attach(filepath.Base(path), data)
	return nil
}

// Embed adds an inline attachment and returns the URL the HTML body uses to
// show it:
//
//	src := message.Embed("logo.png", logo) // "cid:logo.png"
//
// The content id is the filename, so a template can name it before the
// message exists — `<img src="cid:logo.png">` — and embedding two files under
// one name is refused by Validate rather than resolved by guessing.
func (m *Message) Embed(filename string, data []byte) string {
	m.Attachments = append(m.Attachments, Attachment{Filename: filename, Data: data, ContentID: filename})
	return "cid:" + filename
}

// Validate reports what would make a message unsendable, before a transport
// is dialled.
//
// Both bodies being empty is an error rather than a blank email: an empty
// message is always a bug, and a relay that accepts it has published the bug
// to a real person.
//
// A message with only Bcc recipients is valid. It goes out addressed to
// "undisclosed-recipients", which is what a mail client does too.
func (m *Message) Validate() error {
	if len(m.To)+len(m.Cc)+len(m.Bcc) == 0 {
		return ErrNoRecipient
	}
	for _, list := range [][]Address{m.To, m.Cc, m.Bcc} {
		if err := validRecipients(list); err != nil {
			return err
		}
	}
	for _, reply := range m.ReplyTo {
		if _, err := mail.ParseAddress(reply.Email); err != nil {
			return errors.Join(ErrBadAddress, fmt.Errorf("reply-to %q: %w", reply.Email, err))
		}
	}
	if strings.TrimSpace(m.From.Email) == "" {
		return ErrNoSender
	}
	if _, err := mail.ParseAddress(m.From.Email); err != nil {
		return errors.Join(ErrBadSender, err)
	}
	if strings.TrimSpace(m.Subject) == "" {
		return ErrNoSubject
	}
	if strings.TrimSpace(m.HTML) == "" && strings.TrimSpace(m.Text) == "" {
		return ErrNoBody
	}
	if err := m.validHeaders(); err != nil {
		return err
	}
	return m.validAttachments()
}

func validRecipients(list []Address) error {
	for _, to := range list {
		if strings.TrimSpace(to.Email) == "" {
			return ErrNoRecipient
		}
		if _, err := mail.ParseAddress(to.Email); err != nil {
			return errors.Join(ErrBadAddress, err)
		}
	}
	return nil
}

// reservedHeaders are written by the encoder from the message's own fields.
var reservedHeaders = map[string]bool{
	"From": true, "To": true, "Cc": true, "Bcc": true, "Reply-To": true,
	"Subject": true, "Date": true, "Message-Id": true, "Mime-Version": true,
	"Content-Type": true, "Content-Transfer-Encoding": true,
}

// validHeaders refuses a header that could forge another.
//
// A value is usually something a request supplied — a campaign name, a
// tracking tag — and a line break in it would start a header of the
// attacker's choosing, or end the headers and start a body. That is header
// injection, and it is refused rather than stripped because a stripped value
// is a different value from the one the caller meant to send.
func (m *Message) validHeaders() error {
	for name, value := range m.Headers {
		if !validHeaderName(name) {
			return fmt.Errorf("%w: %q is not a valid header name", ErrBadHeader, name)
		}
		if reservedHeaders[textproto.CanonicalMIMEHeaderKey(name)] {
			return fmt.Errorf("%w: %s is written from the message's own fields; set the field instead", ErrBadHeader, name)
		}
		if strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("%w: the value of %s contains a line break", ErrBadHeader, name)
		}
	}
	if id := m.MessageID; id != "" {
		if strings.ContainsAny(id, "<> \t\r\n") || strings.Count(id, "@") != 1 ||
			strings.HasPrefix(id, "@") || strings.HasSuffix(id, "@") {
			return fmt.Errorf("%w: message id %q is not of the form left@right", ErrBadHeader, id)
		}
	}
	return nil
}

// validHeaderName is RFC 5322's field-name: printable ASCII except the colon.
func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		if c := name[i]; c < 33 || c > 126 || c == ':' {
			return false
		}
	}
	return true
}

func (m *Message) validAttachments() error {
	ids := map[string]bool{}
	for i, a := range m.Attachments {
		if strings.TrimSpace(a.Filename) == "" {
			return fmt.Errorf("%w: attachment %d has no filename", ErrBadAttachment, i)
		}
		if strings.ContainsAny(a.Filename, "\r\n") {
			return fmt.Errorf("%w: the filename %q contains a line break", ErrBadAttachment, a.Filename)
		}
		if a.ContentType != "" {
			if _, _, err := mime.ParseMediaType(a.ContentType); err != nil {
				return fmt.Errorf("%w: %s has content type %q: %v", ErrBadAttachment, a.Filename, a.ContentType, err)
			}
		}
		if a.ContentID == "" {
			continue
		}
		if strings.ContainsAny(a.ContentID, "<> \t\r\n") {
			return fmt.Errorf("%w: content id %q cannot contain angle brackets or whitespace", ErrBadAttachment, a.ContentID)
		}
		if ids[a.ContentID] {
			return fmt.Errorf("%w: two inline attachments share the content id %q", ErrBadAttachment, a.ContentID)
		}
		ids[a.ContentID] = true
	}
	return nil
}

// EnsureMessageID assigns a Message-ID if the message has none, and returns
// it.
//
// The right-hand side is the sender's domain, which is what RFC 5322 asks for
// and what keeps the id unique without coordination: the left-hand side is
// 128 random bits.
func (m *Message) EnsureMessageID() string {
	if m.MessageID == "" {
		m.MessageID = NewMessageID(m.From.Email)
	}
	return m.MessageID
}

// NewMessageID returns a fresh Message-ID for a sender, without the angle
// brackets.
func NewMessageID(sender string) string {
	var random [16]byte
	_, _ = rand.Read(random[:])
	domain := "localhost"
	if at := strings.LastIndex(sender, "@"); at >= 0 && at < len(sender)-1 {
		domain = sender[at+1:]
	}
	return hex.EncodeToString(random[:]) + "@" + domain
}

// EncodedSubject returns the subject encoded for a header, so a non-ASCII
// subject survives.
func (m *Message) EncodedSubject() string {
	return mime.QEncoding.Encode("utf-8", m.Subject)
}

// Recipients returns the envelope recipients: To, then Cc, then Bcc, each
// address once.
//
// Once, compared without regard to case, because an address named in both To
// and Cc is one mailbox, and a relay asked for it twice delivers it twice.
func (m *Message) Recipients() []string {
	out := make([]string, 0, len(m.To)+len(m.Cc)+len(m.Bcc))
	seen := map[string]bool{}
	for _, list := range [][]Address{m.To, m.Cc, m.Bcc} {
		for _, address := range list {
			key := strings.ToLower(address.Email)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, address.Email)
		}
	}
	return out
}

var (
	ErrNoRecipient = errors.New("mail: the message has no recipient")
	ErrNoSender    = errors.New("mail: the message has no sender; set From or Provider.From")
	ErrBadSender   = errors.New("mail: the sender address is not valid")
	ErrNoSubject   = errors.New("mail: the message has no subject")
	ErrNoBody      = errors.New("mail: the message has neither an HTML nor a text body")
	ErrBadAddress  = errors.New("mail: a recipient address is not valid")
	ErrNoMailer    = errors.New("mail: no mailer is configured; register mail.Provider")
	// ErrBadHeader covers a header that is malformed, reserved, or carries a
	// line break, and a Message-ID that is not of the form left@right.
	ErrBadHeader = errors.New("mail: a header is not valid")
	// ErrBadAttachment covers an attachment without a filename, with an
	// unreadable content type, or with an inline content id that is
	// malformed or used twice.
	ErrBadAttachment = errors.New("mail: an attachment is not valid")
)

// Mailable is a message the application describes once, in one place, so the
// subject and the template are not scattered across handlers.
type Mailable interface {
	Build(ctx Context, r Renderer) (*Message, error)
}

// Renderer turns a template name and data into an HTML body and a plain-text
// alternative.
//
// It is passed into Build rather than resolved from a container, so a
// Mailable is a plain value that can be constructed and asserted on in a test
// without an application.
type Renderer interface {
	Render(name string, data any) (html, text string, err error)
}

// Transport delivers a built message.
type Transport interface {
	Send(ctx Context, m *Message) error
}
