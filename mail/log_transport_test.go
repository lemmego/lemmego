package mail_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"lemmego.org/mail"
)

// captureLog installs a JSON logger over a buffer and restores the previous
// default afterwards.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buffer := &bytes.Buffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(buffer, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return buffer
}

func verification() *mail.Message {
	return &mail.Message{
		From:    mail.Address{Name: "Productshore", Email: "hello@productshore.test"},
		To:      []mail.Address{{Name: "Ada Lovelace", Email: "ada@example.com"}},
		Subject: "Confirm your email address",
		HTML:    `<a href="https://productshore.test/verify-email/confirm?token=abc123">Confirm</a>`,
		Text:    "Confirm my address https://productshore.test/verify-email/confirm?token=abc123",
	}
}

// TestTheLogTransportAlwaysRecordsTheEnvelope — without this there is no way
// to tell "mail was not configured" from "mail was never sent".
func TestTheLogTransportAlwaysRecordsTheEnvelope(t *testing.T) {
	buffer := captureLog(t)

	if err := mail.NewLogTransport().Send(context.Background(), verification()); err != nil {
		t.Fatal(err)
	}

	logged := buffer.String()
	for _, want := range []string{"ada@example.com", "Confirm your email address", "hello@productshore.test"} {
		if !strings.Contains(logged, want) {
			t.Errorf("the envelope is missing %q from %q", want, logged)
		}
	}
}

// TestBodiesAreLoggedOnlyWhenAsked. The link is the whole point of a
// verification email, and also a working credential, so which side of that
// trade applies has to be a decision and not an accident.
func TestBodiesAreLoggedOnlyWhenAsked(t *testing.T) {
	const link = "token=abc123"

	t.Run("omitted by default", func(t *testing.T) {
		buffer := captureLog(t)
		if err := mail.NewLogTransport().Send(context.Background(), verification()); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(buffer.String(), link) {
			t.Error("a credential reached the log from a transport that was not asked for bodies")
		}
	})

	t.Run("included when asked", func(t *testing.T) {
		buffer := captureLog(t)
		transport := &mail.LogTransport{Bodies: true}
		if err := transport.Send(context.Background(), verification()); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buffer.String(), link) {
			t.Errorf("Bodies: true did not log the body: %q", buffer.String())
		}
	})
}

// TestTheLogTransportRecordsTheWholeEnvelope: copies, blind copies, the
// Message-ID a webhook will name, and which files were attached — but never a
// file's contents, whatever Bodies says, because a log is no place for an
// invoice.
func TestTheLogTransportRecordsTheWholeEnvelope(t *testing.T) {
	buffer := captureLog(t)

	m := verification()
	m.Cc = []mail.Address{{Email: "grace@example.com"}}
	m.Bcc = []mail.Address{{Email: "audit@productshore.test"}}
	m.Attach("invoice.pdf", []byte("SECRET-INVOICE-BYTES"))

	if err := (&mail.LogTransport{Bodies: true}).Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if m.MessageID == "" {
		t.Fatal("the log transport did not assign a Message-ID")
	}

	var entry map[string]any
	if err := json.Unmarshal(buffer.Bytes(), &entry); err != nil {
		t.Fatalf("log line: %v", err)
	}
	if entry["message_id"] != m.MessageID {
		t.Errorf("message_id = %v, want %s", entry["message_id"], m.MessageID)
	}
	if fmt.Sprint(entry["to"]) != "[ada@example.com]" {
		t.Errorf("to = %v; To only, the others have their own keys", entry["to"])
	}
	if fmt.Sprint(entry["cc"]) != "[grace@example.com]" || fmt.Sprint(entry["bcc"]) != "[audit@productshore.test]" {
		t.Errorf("cc = %v, bcc = %v", entry["cc"], entry["bcc"])
	}
	if fmt.Sprint(entry["attachments"]) != "[invoice.pdf (20 bytes)]" {
		t.Errorf("attachments = %v", entry["attachments"])
	}
	if strings.Contains(buffer.String(), "SECRET-INVOICE-BYTES") {
		t.Error("an attachment's contents reached the log")
	}
}

func TestTheLogTransportOmitsEmptyLists(t *testing.T) {
	buffer := captureLog(t)
	if err := mail.NewLogTransport().Send(context.Background(), verification()); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"cc"`, `"bcc"`, `"attachments"`} {
		if strings.Contains(buffer.String(), key) {
			t.Errorf("logged an empty %s", key)
		}
	}
}
