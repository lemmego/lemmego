package mail_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	lmail "lemmego.org/mail"
	"lemmego.org/mail/mailtest"

	"lemmego.org/notify"
	mailchan "lemmego.org/notify/channel/mail"
)

type user struct {
	id    string
	email string
}

func (u user) NotifiableKey() (string, string) { return "user", u.id }

func (u user) MailAddress() (lmail.Address, bool) {
	if u.email == "" {
		return lmail.Address{}, false
	}
	return lmail.Address{Name: "Ada", Email: u.email}, true
}

// unroutable has no MailAddress at all, which is the shape of a notifiable
// that was never meant to be mailed.
type unroutable struct{}

func (unroutable) NotifiableKey() (string, string) { return "system", "1" }

type matched struct{ to []lmail.Address }

func (matched) Via(notify.Notifiable) []string { return []string{mailchan.Name} }

func (m matched) ToMail(context.Context, notify.Notifiable) (lmail.Mailable, error) {
	return body{to: m.to}, nil
}

type body struct{ to []lmail.Address }

func (b body) Build(lmail.Context, lmail.Renderer) (*lmail.Message, error) {
	return &lmail.Message{
		To:      b.to,
		Subject: "You matched",
		Text:    "Somebody wants to talk to you.",
	}, nil
}

// unmailable names the mail channel without implementing Mailable.
type unmailable struct{}

func (unmailable) Via(notify.Notifiable) []string { return []string{mailchan.Name} }

func mailer(t *testing.T) (*lmail.Mailer, *mailtest.Recorder) {
	t.Helper()
	recorder := mailtest.NewRecorder()
	return lmail.New(recorder, lmail.NewRenderer(t.TempDir()),
		lmail.Address{Name: "Productshore", Email: "hello@example.com"}), recorder
}

func TestANotificationIsMailedToTheRecipient(t *testing.T) {
	sender, recorder := mailer(t)
	// Inline rather than queued, because a test asserting on the transport
	// should not also need a worker.
	n := notify.New(mailchan.New(sender, mailchan.WithQueue(false)))

	if err := n.Send(context.Background(), user{"1", "ada@example.com"}, matched{}); err != nil {
		t.Fatalf("sending: %v", err)
	}

	if recorder.Count() != 1 {
		t.Fatalf("sent %d messages, want 1", recorder.Count())
	}
	message := recorder.Last()
	if len(message.To) != 1 || message.To[0].Email != "ada@example.com" {
		t.Fatalf("addressed to %v, want ada@example.com", message.To)
	}
	if message.Subject != "You matched" {
		t.Fatalf("got subject %q", message.Subject)
	}
	// Filled in from the mailer's own From, since the notification set none.
	if message.From.Email != "hello@example.com" {
		t.Fatalf("got from %q, want the mailer's default", message.From.Email)
	}
}

func TestANotificationMayAddressItsOwnMail(t *testing.T) {
	sender, recorder := mailer(t)
	n := notify.New(mailchan.New(sender, mailchan.WithQueue(false)))

	// A notification addressed somewhere other than its notifiable — an
	// operator, a shared inbox — must not be overwritten.
	operator := []lmail.Address{{Email: "ops@example.com"}}
	if err := n.Send(context.Background(), user{"1", "ada@example.com"},
		matched{to: operator}); err != nil {
		t.Fatalf("sending: %v", err)
	}

	if got := recorder.Last().To[0].Email; got != "ops@example.com" {
		t.Fatalf("addressed to %q, want the address the notification set", got)
	}
}

func TestARecipientWithNoAddressIsReportedAsNoRoute(t *testing.T) {
	sender, recorder := mailer(t)
	n := notify.New(mailchan.New(sender, mailchan.WithQueue(false)))

	err := n.Send(context.Background(), user{"1", ""}, matched{})
	if !errors.Is(err, notify.ErrNoRoute) {
		t.Fatalf("got %v, want ErrNoRoute — an unconfirmed address is a state, "+
			"not a bug, and notify logs the two differently", err)
	}
	if recorder.Count() != 0 {
		t.Fatal("a message was sent to nobody")
	}
}

func TestANotifiableThatCannotBeMailedSaysWhatIsMissing(t *testing.T) {
	sender, _ := mailer(t)
	n := notify.New(mailchan.New(sender, mailchan.WithQueue(false)))

	err := n.Send(context.Background(), unroutable{}, matched{})
	if !errors.Is(err, notify.ErrNoRoute) {
		t.Fatalf("got %v, want ErrNoRoute", err)
	}
	if !strings.Contains(err.Error(), "MailAddress") {
		t.Fatalf("the error does not name the missing method: %v", err)
	}
}

func TestANotificationThatCannotBeMailedSaysWhatIsMissing(t *testing.T) {
	sender, _ := mailer(t)
	channel := mailchan.New(sender, mailchan.WithQueue(false))
	n := notify.New(channel)

	err := n.Send(context.Background(), user{"1", "ada@example.com"}, unmailable{})
	if !errors.Is(err, notify.ErrUnsupported) {
		t.Fatalf("got %v, want ErrUnsupported", err)
	}
	if !strings.Contains(err.Error(), "mail.Mailable") || !strings.Contains(err.Error(), "ToMail") {
		t.Fatalf("the error does not say what is missing: %v", err)
	}

	// And Supports says the same sentence without sending anything, which is
	// what makes the pairing checkable in a test.
	if err := n.Supports(user{"1", "ada@example.com"}, unmailable{}); err == nil ||
		!strings.Contains(err.Error(), "ToMail") {
		t.Fatalf("Supports did not report the missing method: %v", err)
	}
}

func TestATransportFailureIsReported(t *testing.T) {
	recorder := mailtest.NewRecorder()
	recorder.Err = errors.New("the relay refused it")
	sender := lmail.New(recorder, lmail.NewRenderer(t.TempDir()),
		lmail.Address{Email: "hello@example.com"})
	n := notify.New(mailchan.New(sender, mailchan.WithQueue(false)))

	err := n.Send(context.Background(), user{"1", "ada@example.com"}, matched{})
	if err == nil || !strings.Contains(err.Error(), "the relay refused it") {
		t.Fatalf("got %v, want the transport's own failure", err)
	}
}

// localizedReader is a notifiable that has chosen a language.
type localizedReader struct {
	email  string
	locale string
	known  bool
}

func (r localizedReader) NotifiableKey() (string, string) { return "user", "1" }
func (r localizedReader) MailAddress() (lmail.Address, bool) {
	return lmail.Address{Email: r.email}, r.email != ""
}
func (r localizedReader) PreferredLocale() (string, bool) { return r.locale, r.known }

// TestAPreferredLocaleReachesTheMailer, through a context the application
// shapes, so neither module learns what the other means by a language.
func TestAPreferredLocaleReachesTheMailer(t *testing.T) {
	var seen string
	recorder := mailtest.NewRecorder()
	mailer := lmail.New(recorder, lmail.NewRenderer(t.TempDir()), lmail.Address{Email: "hello@example.test"},
		lmail.WithLocale(func(ctx lmail.Context) string {
			locale, _ := ctx.Value(testLocaleKey{}).(string)
			seen = locale
			return locale
		}),
	)

	channel := mailchan.New(mailer,
		mailchan.WithQueue(false),
		mailchan.WithLocale(func(ctx context.Context, locale string) context.Context {
			return context.WithValue(ctx, testLocaleKey{}, locale)
		}),
	)

	to := localizedReader{email: "reader@example.test", locale: "fr", known: true}
	if err := channel.Send(context.Background(), to, matched{}); err != nil {
		t.Fatal(err)
	}
	if seen != "fr" {
		t.Errorf("the mailer saw locale %q, want fr", seen)
	}
}

// TestNoPreferenceLooksNothingLikeAPreferenceForTheDefault.
//
// The (value, ok) pair exists so a recipient can say "I have never chosen",
// and that has to reach the mailer as an empty string — not as the default
// locale — or every send stats a directory named after the language it was
// already going to use.
func TestNoPreferenceLooksNothingLikeAPreferenceForTheDefault(t *testing.T) {
	var asked bool
	var seen string
	recorder := mailtest.NewRecorder()
	mailer := lmail.New(recorder, lmail.NewRenderer(t.TempDir()), lmail.Address{Email: "hello@example.test"},
		lmail.WithLocale(func(ctx lmail.Context) string {
			asked = true
			seen, _ = ctx.Value(testLocaleKey{}).(string)
			return seen
		}),
	)
	channel := mailchan.New(mailer,
		mailchan.WithQueue(false),
		mailchan.WithLocale(func(ctx context.Context, locale string) context.Context {
			return context.WithValue(ctx, testLocaleKey{}, locale)
		}),
	)

	to := localizedReader{email: "reader@example.test", known: false}
	if err := channel.Send(context.Background(), to, matched{}); err != nil {
		t.Fatal(err)
	}
	if !asked {
		t.Fatal("the mailer never consulted the locale function")
	}
	if seen != "" {
		t.Errorf("locale = %q; a recipient who has chosen nothing must not be "+
			"reported as choosing the default", seen)
	}
}

// TestAnUnwiredWithLocaleStillDelivers, loudly.
//
// The preference is dropped because there is nowhere to put it, and the mail
// goes out in the default language — which is right. What is not acceptable is
// doing it silently, so this asserts the delivery and leaves the warning to
// the one place it can be observed: it is logged once per process, naming the
// type.
func TestAnUnwiredWithLocaleStillDelivers(t *testing.T) {
	recorder := mailtest.NewRecorder()
	mailer := lmail.New(recorder, lmail.NewRenderer(t.TempDir()), lmail.Address{Email: "hello@example.test"})
	channel := mailchan.New(mailer, mailchan.WithQueue(false))

	to := localizedReader{email: "reader@example.test", locale: "fr", known: true}
	if err := channel.Send(context.Background(), to, matched{}); err != nil {
		t.Fatalf("an unwired locale must cost a language, not the notification: %v", err)
	}
	if len(recorder.Messages()) != 1 {
		t.Errorf("sent %d messages, want 1", len(recorder.Messages()))
	}
}

type testLocaleKey struct{}

// model is a notifiable with Email and Name fields and no MailAddress.
type model struct {
	ID    uint64
	Name  string
	Email string
}

func (m *model) NotifiableKey() (string, string) { return "user", "7" }

// keyOnly has no address at all.
type keyOnly struct{ ID string }

func (keyOnly) NotifiableKey() (string, string) { return "user", "8" }

// A notifiable that does not implement Recipient is mailed at its Email
// field, named by its Name field; an empty Email is no route, and a type with
// no Email field says it has neither.
func TestAModelWithAnEmailFieldIsMailedWithoutAnAdapter(t *testing.T) {
	sender, recorder := mailer(t)
	n := notify.New(mailchan.New(sender, mailchan.WithQueue(false)))

	if err := n.Send(context.Background(), &model{ID: 7, Name: "Ada", Email: "ada@example.com"}, matched{}); err != nil {
		t.Fatalf("sending: %v", err)
	}
	if to := recorder.Last().To; len(to) != 1 || to[0].Email != "ada@example.com" || to[0].Name != "Ada" {
		t.Fatalf("addressed to %v", to)
	}
	if err := n.Send(context.Background(), &model{ID: 7}, matched{}); !errors.Is(err, notify.ErrNoRoute) {
		t.Fatalf("an empty Email: %v, want ErrNoRoute", err)
	}
	err := n.Send(context.Background(), keyOnly{ID: "8"}, matched{})
	if !errors.Is(err, notify.ErrNoRoute) || !strings.Contains(err.Error(), "Email field") {
		t.Fatalf("a type with no address: %v", err)
	}
}
