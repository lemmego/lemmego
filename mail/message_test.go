package mail_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lemmego.org/mail"
)

func complete() *mail.Message {
	return &mail.Message{
		From:    mail.Address{Email: "hello@example.test"},
		To:      []mail.Address{{Email: "ada@example.test"}},
		Subject: "Hello",
		Text:    "Hello",
	}
}

func TestValidateAcceptsCcBccAndABccOnlyMessage(t *testing.T) {
	m := complete()
	m.Cc = []mail.Address{{Email: "grace@example.test"}}
	m.Bcc = []mail.Address{{Email: "audit@example.test"}}
	m.ReplyTo = []mail.Address{{Email: "support@example.test"}}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}

	// Blind recipients only is a newsletter, and a valid message.
	m.To, m.Cc = nil, nil
	if err := m.Validate(); err != nil {
		t.Fatalf("a Bcc-only message was refused: %v", err)
	}
}

func TestValidateRefusesEachBadField(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*mail.Message)
		want   error
	}{
		{"no recipient anywhere", func(m *mail.Message) { m.To = nil }, mail.ErrNoRecipient},
		{"blank cc", func(m *mail.Message) { m.Cc = []mail.Address{{Email: " "}} }, mail.ErrNoRecipient},
		{"bad cc", func(m *mail.Message) { m.Cc = []mail.Address{{Email: "not an address"}} }, mail.ErrBadAddress},
		{"bad bcc", func(m *mail.Message) { m.Bcc = []mail.Address{{Email: "nope"}} }, mail.ErrBadAddress},
		{"bad reply-to", func(m *mail.Message) { m.ReplyTo = []mail.Address{{Email: "nope"}} }, mail.ErrBadAddress},
		{"bad sender", func(m *mail.Message) { m.From.Email = "hello at example" }, mail.ErrBadSender},
		{"injected header", func(m *mail.Message) {
			m.Headers = map[string]string{"X-Campaign": "spring\r\nBcc: everyone@example.test"}
		}, mail.ErrBadHeader},
		{"bare newline in header", func(m *mail.Message) { m.Headers = map[string]string{"X-Tag": "a\nb"} }, mail.ErrBadHeader},
		{"reserved header", func(m *mail.Message) { m.Headers = map[string]string{"from": "ceo@example.test"} }, mail.ErrBadHeader},
		{"reserved message-id header", func(m *mail.Message) { m.Headers = map[string]string{"Message-ID": "<x@y>"} }, mail.ErrBadHeader},
		{"empty header name", func(m *mail.Message) { m.Headers = map[string]string{"": "x"} }, mail.ErrBadHeader},
		{"header name with a colon", func(m *mail.Message) { m.Headers = map[string]string{"X-A:B": "x"} }, mail.ErrBadHeader},
		{"header name with a space", func(m *mail.Message) { m.Headers = map[string]string{"X A": "x"} }, mail.ErrBadHeader},
		{"header name with non-ASCII", func(m *mail.Message) { m.Headers = map[string]string{"X-Ä": "x"} }, mail.ErrBadHeader},
		{"message id with brackets", func(m *mail.Message) { m.MessageID = "<a@b>" }, mail.ErrBadHeader},
		{"message id without @", func(m *mail.Message) { m.MessageID = "ab" }, mail.ErrBadHeader},
		{"message id with two @", func(m *mail.Message) { m.MessageID = "a@b@c" }, mail.ErrBadHeader},
		{"message id with empty left", func(m *mail.Message) { m.MessageID = "@b" }, mail.ErrBadHeader},
		{"message id with empty right", func(m *mail.Message) { m.MessageID = "a@" }, mail.ErrBadHeader},
		{"message id with a space", func(m *mail.Message) { m.MessageID = "a b@c" }, mail.ErrBadHeader},
		{"attachment without filename", func(m *mail.Message) { m.Attach(" ", []byte("x")) }, mail.ErrBadAttachment},
		{"attachment filename with a newline", func(m *mail.Message) { m.Attach("a\r\nb.pdf", []byte("x")) }, mail.ErrBadAttachment},
		{"attachment with a bad content type", func(m *mail.Message) {
			m.Attachments = []mail.Attachment{{Filename: "a.bin", ContentType: "not a type;;", Data: []byte("x")}}
		}, mail.ErrBadAttachment},
		{"content id with brackets", func(m *mail.Message) {
			m.Attachments = []mail.Attachment{{Filename: "logo.png", ContentID: "<logo>", Data: []byte("x")}}
		}, mail.ErrBadAttachment},
		{"content id used twice", func(m *mail.Message) {
			m.Embed("logo.png", []byte("x"))
			m.Embed("logo.png", []byte("y"))
		}, mail.ErrBadAttachment},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := complete()
			test.mutate(m)
			if err := m.Validate(); !errors.Is(err, test.want) {
				t.Fatalf("Validate() = %v, want %v", err, test.want)
			}
		})
	}
}

func TestValidateAcceptsWellFormedHeadersAndAttachments(t *testing.T) {
	m := complete()
	m.Headers = map[string]string{"X-Campaign": "spring — sale", "List-Unsubscribe": "<https://example.test/u>"}
	m.MessageID = "abc.123@example.test"
	m.Attachments = []mail.Attachment{
		{Filename: "invoice.pdf", ContentType: "application/pdf", Data: []byte("%PDF")},
		{Filename: "notes.txt", ContentType: "text/plain; charset=utf-8", Data: []byte("hi")},
	}
	m.Embed("logo.png", []byte("png"))
	m.Embed("banner.png", []byte("png"))
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
}

func TestRecipientsIsTheEnvelopeEachAddressOnce(t *testing.T) {
	m := complete()
	m.To = []mail.Address{{Email: "ada@example.test"}, {Email: "ADA@example.test"}}
	m.Cc = []mail.Address{{Email: "grace@example.test"}, {Email: "ada@example.test"}}
	m.Bcc = []mail.Address{{Email: "audit@example.test"}, {Email: "Grace@example.test"}}

	got := strings.Join(m.Recipients(), ",")
	want := "ada@example.test,grace@example.test,audit@example.test"
	if got != want {
		t.Fatalf("Recipients() = %s, want %s", got, want)
	}
}

func TestAttachAttachFileAndEmbed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(path, []byte("a,b\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	m := complete()
	if got := m.Attach("invoice.pdf", []byte("%PDF")); got != m {
		t.Error("Attach should return the message for chaining")
	}
	if err := m.AttachFile(path); err != nil {
		t.Fatal(err)
	}
	if src := m.Embed("logo.png", []byte("png")); src != "cid:logo.png" {
		t.Errorf("Embed() = %q, want cid:logo.png", src)
	}

	if len(m.Attachments) != 3 {
		t.Fatalf("got %d attachments, want 3", len(m.Attachments))
	}
	if a := m.Attachments[1]; a.Filename != "report.csv" || string(a.Data) != "a,b\n" || a.Inline() {
		t.Errorf("AttachFile produced %+v", a)
	}
	if a := m.Attachments[2]; !a.Inline() || a.ContentID != "logo.png" {
		t.Errorf("Embed produced %+v", a)
	}
	if m.Attachments[0].Inline() {
		t.Error("a plain attachment reported itself inline")
	}

	if err := m.AttachFile(filepath.Join(t.TempDir(), "missing.pdf")); err == nil ||
		!strings.Contains(err.Error(), "missing.pdf") || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("AttachFile(missing) = %v", err)
	}
}

func TestEnsureMessageIDAssignsOnceFromTheSenderDomain(t *testing.T) {
	m := complete()
	id := m.EnsureMessageID()
	if !strings.HasSuffix(id, "@example.test") || len(id) != 32+len("@example.test") {
		t.Fatalf("EnsureMessageID() = %q", id)
	}
	if again := m.EnsureMessageID(); again != id {
		t.Fatalf("a second call replaced the id: %q then %q", id, again)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("a generated id did not validate: %v", err)
	}

	explicit := complete()
	explicit.MessageID = "mine@example.test"
	if got := explicit.EnsureMessageID(); got != "mine@example.test" {
		t.Fatalf("an explicit id was replaced with %q", got)
	}
}

func TestNewMessageIDIsUniqueAndFallsBackToLocalhost(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		id := mail.NewMessageID("a@example.test")
		if seen[id] {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = true
	}
	for _, sender := range []string{"", "nodomain", "trailing@"} {
		if got := mail.NewMessageID(sender); !strings.HasSuffix(got, "@localhost") {
			t.Errorf("NewMessageID(%q) = %q, want an @localhost id", sender, got)
		}
	}
}

func TestPermanentWrapsAndIsRecognised(t *testing.T) {
	if mail.Permanent(nil) != nil {
		t.Fatal("Permanent(nil) should be nil")
	}

	cause := errors.New("550 no such user")
	err := mail.Permanent(cause)
	if err.Error() != cause.Error() {
		t.Errorf("Error() = %q, want the cause's text", err.Error())
	}
	if !errors.Is(err, mail.ErrPermanent) || !errors.Is(err, cause) || errors.Unwrap(err) != cause {
		t.Error("a permanent error must be ErrPermanent and still unwrap to its cause")
	}
	if !mail.IsPermanent(fmt.Errorf("sending: %w", err)) {
		t.Error("IsPermanent did not see through wrapping")
	}
}

func TestIsPermanentClassifiesEveryInvalidMessage(t *testing.T) {
	for _, err := range []error{
		mail.ErrPermanent, mail.ErrNoRecipient, mail.ErrNoSender, mail.ErrBadSender,
		mail.ErrNoSubject, mail.ErrNoBody, mail.ErrBadAddress, mail.ErrBadHeader, mail.ErrBadAttachment,
	} {
		if !mail.IsPermanent(err) {
			t.Errorf("IsPermanent(%v) = false", err)
		}
	}
	// Fixable by fixing the deployment, and the queued message is still good.
	for _, err := range []error{nil, mail.ErrNoMailer, errors.New("connection reset")} {
		if mail.IsPermanent(err) {
			t.Errorf("IsPermanent(%v) = true", err)
		}
	}
}

func TestAPIErrorNamesTheProviderAndItsCode(t *testing.T) {
	withCode := &mail.APIError{Provider: "postmark", Status: 422, Code: "406", Message: "inactive recipient"}
	if got := withCode.Error(); got != "mail: postmark refused the message (422, 406): inactive recipient" {
		t.Errorf("Error() = %q", got)
	}
	withoutCode := &mail.APIError{Provider: "mailgun", Status: 401, Message: "Forbidden"}
	if got := withoutCode.Error(); got != "mail: mailgun refused the message (401): Forbidden" {
		t.Errorf("Error() = %q", got)
	}
}

func TestMediaTypeInfersAndFallsBack(t *testing.T) {
	for _, test := range []struct {
		attachment mail.Attachment
		want       string
	}{
		{mail.Attachment{Filename: "a.pdf"}, "application/pdf"},
		{mail.Attachment{Filename: "logo", Data: []byte("\x89PNG\r\n\x1a\n")}, "image/png"},
		{mail.Attachment{Filename: "a.csv", ContentType: "text/csv"}, "text/csv"},
		{mail.Attachment{Filename: "x", ContentType: ";;"}, "application/octet-stream"},
	} {
		if got := test.attachment.MediaType(); got != test.want {
			t.Errorf("MediaType(%+v) = %q, want %q", test.attachment, got, test.want)
		}
	}
}
