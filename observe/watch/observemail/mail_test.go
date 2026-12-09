package observemail_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"lemmego.org/mail"
	"lemmego.org/observe"
	"lemmego.org/observe/store/memory"
	"lemmego.org/observe/watch/observemail"
)

type fakeTransport struct {
	sent int
	err  error
}

func (f *fakeTransport) Send(mail.Context, *mail.Message) error {
	f.sent++
	return f.err
}

// TestItDecoratesRatherThanReplaces, which is the distinction that matters:
// mailtest's recorder substitutes for the transport and delivers nothing, so
// it cannot be used to watch a real one.
func TestItDecoratesRatherThanReplaces(t *testing.T) {
	store := memory.New()
	recorder := observe.New(store)
	t.Cleanup(func() { _ = recorder.Close(context.Background()) })

	real := &fakeTransport{}
	watched := observemail.Watch(real, recorder)

	err := watched.Send(context.Background(), &mail.Message{
		Subject: "Confirm your address",
		From:    mail.Address{Email: "hello@example.com"},
		To:      []mail.Address{{Email: "ada@example.com"}},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if real.sent != 1 {
		t.Fatalf("the real transport sent %d messages, want 1 — the watcher "+
			"replaced it rather than wrapping it", real.sent)
	}
}

// TestTheBodyIsNotRecorded.
//
// A rendered body is where a password-reset link lives, and a link is a
// credential: anybody who could read this table could use it.
func TestTheBodyIsNotRecorded(t *testing.T) {
	store := memory.New()
	recorder := observe.New(store)

	watched := observemail.Watch(&fakeTransport{}, recorder)
	ctx := observe.WithRequestID(context.Background(), "req-1")

	if err := watched.Send(ctx, &mail.Message{
		Subject: "Reset your password",
		From:    mail.Address{Email: "hello@example.com"},
		To:      []mail.Address{{Email: "ada@example.com"}},
		HTML:    `<a href="https://example.com/reset?token=sekrit">Reset</a>`,
		Text:    "https://example.com/reset?token=sekrit",
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if err := recorder.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	entries, err := store.Entries(context.Background(), observe.Query{RequestID: "req-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1", len(entries))
	}

	payload := string(entries[0].Data)
	if strings.Contains(payload, "sekrit") {
		t.Errorf("a reset token was recorded: %s", payload)
	}
	// The envelope is what answers "was it sent, and to whom".
	for _, want := range []string{"Reset your password", "ada@example.com"} {
		if !strings.Contains(payload, want) {
			t.Errorf("the envelope is missing %q: %s", want, payload)
		}
	}
}

// TestAFailedSendIsRecordedAndReturned, because a swallowed error here would
// be worse than no recording at all.
func TestAFailedSendIsRecordedAndReturned(t *testing.T) {
	store := memory.New()
	recorder := observe.New(store)

	boom := errors.New("no route to host")
	watched := observemail.Watch(&fakeTransport{err: boom}, recorder)

	err := watched.Send(context.Background(), &mail.Message{Subject: "hi"})
	if !errors.Is(err, boom) {
		t.Fatalf("Send returned %v, want the transport's error", err)
	}
	if err := recorder.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	entries, err := store.Entries(context.Background(), observe.Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !entries[0].Failed() {
		t.Errorf("the failure was not recorded: %+v", entries)
	}
}

// TestANilRecorderReturnsTheTransportUntouched, so wiring it with recording
// off costs nothing.
func TestANilRecorderReturnsTheTransportUntouched(t *testing.T) {
	real := &fakeTransport{}
	if got := observemail.Watch(real, nil); got != mail.Transport(real) {
		t.Error("a nil recorder produced a wrapper rather than the transport itself")
	}
}

// TestTheWholeEnvelopeIsRecorded: copies, blind copies and the Message-ID a
// bounce webhook will name are what correlate a delivery problem back to a
// request — and attachments by name only, for the reason the body is absent.
func TestTheWholeEnvelopeIsRecorded(t *testing.T) {
	store := memory.New()
	recorder := observe.New(store)

	watched := observemail.Watch(&fakeTransport{}, recorder)
	message := &mail.Message{
		Subject:   "Your invoice",
		From:      mail.Address{Email: "billing@example.com"},
		To:        []mail.Address{{Email: "ada@example.com"}},
		Cc:        []mail.Address{{Email: "accounts@example.com"}},
		Bcc:       []mail.Address{{Email: "audit@example.com"}},
		MessageID: "inv-42@example.com",
	}
	message.Attach("invoice.pdf", []byte("SECRET-PDF"))
	if err := watched.Send(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	if err := recorder.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	entries, err := store.Entries(context.Background(), observe.Query{})
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %d, %v", len(entries), err)
	}
	var payload map[string]any
	if err := json.Unmarshal(entries[0].Data, &payload); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"cc": "[accounts@example.com]", "bcc": "[audit@example.com]",
		"message_id": "inv-42@example.com", "attachments": "[invoice.pdf]",
	} {
		if got := fmt.Sprint(payload[key]); got != want {
			t.Errorf("%s = %s, want %s", key, got, want)
		}
	}
	if strings.Contains(string(entries[0].Data), "SECRET-PDF") {
		t.Error("an attachment's contents were recorded")
	}
}

// A nil or subjectless message is still recorded, under a placeholder, rather
// than panicking the transport it decorates.
func TestAMessageWithoutASubjectIsStillRecorded(t *testing.T) {
	store := memory.New()
	recorder := observe.New(store)
	watched := observemail.Watch(&fakeTransport{}, recorder)

	if err := watched.Send(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if err := recorder.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Entries(context.Background(), observe.Query{})
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %d, %v", len(entries), err)
	}
	if entries[0].Summary != "mail (no subject)" {
		t.Errorf("Summary = %q", entries[0].Summary)
	}
}
