package mailtest_test

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/mail"
	"lemmego.org/mail/mailtest"
)

type welcome struct{ Name, Email string }

func (w *welcome) Build(_ mail.Context, _ mail.Renderer) (*mail.Message, error) {
	m := &mail.Message{To: []mail.Address{{Email: w.Email}}, Subject: "Welcome, " + w.Name, Text: "Hello " + w.Name}
	m.Attach("terms.txt", []byte("be kind"))
	return m, nil
}

type receipt struct{ Email string }

func (r *receipt) Build(_ mail.Context, _ mail.Renderer) (*mail.Message, error) {
	return &mail.Message{To: []mail.Address{{Email: r.Email}}, Subject: "Receipt", Text: "Paid"}, nil
}

func boot(t *testing.T, transport mail.Transport) *apptest.App {
	t.Helper()
	return apptest.New(t,
		apptest.WithProviders(&mail.Provider{
			Transport: transport,
			Renderer:  mail.NewRenderer(t.TempDir()),
			Configure: func(cfg *mail.Config, _ *app.ConfigContext) {
				cfg.From = mail.Address{Name: "Lemmego", Email: "hello@example.test"}
			},
		}),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Post("/register", func(c app.Context) error {
				if err := mail.Send(c, &welcome{Name: "Ada", Email: "Ada@Example.com"}); err != nil {
					return err
				}
				if err := mail.Queue(c, &receipt{Email: "billing@example.com"}); err != nil {
					return err
				}
				return c.NoContent()
			})
		}),
	)
}

func TestMailIsRecordedNotSent(t *testing.T) {
	relay := mailtest.NewRecorder()
	a := boot(t, relay)
	mails := mailtest.Fake(a)

	a.Post("/register").Send().AssertStatus(204)

	w := mails.AssertSent[*welcome](func(w *welcome) bool { return w.Name == "Ada" })
	if w.Email != "Ada@Example.com" {
		t.Fatalf("AssertSent returned %+v", w)
	}
	mails.AssertQueued[*receipt]()
	mails.AssertSent[*receipt]() // queued mail counts as sent
	mails.AssertNotSent[*welcome](func(w *welcome) bool { return w.Name == "Grace" })
	mails.AssertCount(2)

	msg := mails.AssertSentTo("ada@example.com")
	if msg.Subject != "Welcome, Ada" || msg.Text != "Hello Ada" || msg.From.Email != "hello@example.test" || msg.MessageID == "" {
		t.Fatalf("the recorded message is not the built one: %+v", msg)
	}
	if len(msg.Attachments) != 1 || msg.Attachments[0].Filename != "terms.txt" {
		t.Fatalf("attachments = %+v", msg.Attachments)
	}
	if got := mails.Mailables[*welcome](); len(got) != 1 {
		t.Fatalf("Mailables[*welcome] = %+v", got)
	}
	if relay.Count() != 0 {
		t.Fatalf("the transport received %d messages while mail was faked", relay.Count())
	}
}

func TestNothingSent(t *testing.T) {
	mails := mailtest.Fake(boot(t, mailtest.NewRecorder()))
	mails.AssertNothingSent()
}

// The real transport takes over again when the test that faked mail ends.
func TestTheTransportIsRestored(t *testing.T) {
	relay := mailtest.NewRecorder()
	var mailer *mail.Mailer
	t.Run("fakes", func(t *testing.T) {
		a := boot(t, relay)
		mailer, _ = mail.Get(a.App())
		mailtest.Fake(a)
	})
	if err := mailer.Send(context.Background(), &receipt{Email: "x@example.com"}); err != nil {
		t.Fatal(err)
	}
	if relay.Count() != 1 {
		t.Fatalf("after the fake's test ended the transport received %d messages, want 1", relay.Count())
	}
}

// recorder is a testing.TB whose Fatalf records and stops the goroutine.
type recorder struct {
	testing.TB
	mu  sync.Mutex
	msg string
}

func (r *recorder) Helper() {}
func (r *recorder) Fatalf(format string, args ...any) {
	r.mu.Lock()
	r.msg = fmt.Sprintf(format, args...)
	r.mu.Unlock()
	runtime.Goexit()
}
func (r *recorder) Fatal(args ...any) { r.Fatalf("%s", fmt.Sprint(args...)) }

func TestAFailedAssertionFailsAndSaysWhatWasSent(t *testing.T) {
	a := boot(t, mailtest.NewRecorder())
	mails := mailtest.Fake(a)
	a.Post("/register").Send().AssertStatus(204)
	for name, assertion := range map[string]func(*mailtest.FakeMailer){
		"sent": func(f *mailtest.FakeMailer) {
			f.AssertSent[*welcome](func(w *welcome) bool { return w.Name == "Grace" })
		},
		"queued":   func(f *mailtest.FakeMailer) { f.AssertQueued[*welcome]() },
		"not sent": func(f *mailtest.FakeMailer) { f.AssertNotSent[*receipt]() },
		"nothing":  func(f *mailtest.FakeMailer) { f.AssertNothingSent() },
		"count":    func(f *mailtest.FakeMailer) { f.AssertCount(3) },
		"sent to":  func(f *mailtest.FakeMailer) { f.AssertSentTo("grace@example.com") },
	} {
		rec := &recorder{TB: t}
		done := make(chan struct{})
		go func() { defer close(done); assertion(mails.WithT(rec)) }()
		<-done
		if rec.msg == "" {
			t.Errorf("%s: the assertion passed", name)
		} else if !strings.Contains(rec.msg, `sent *mailtest_test.welcome to Ada@Example.com: "Welcome, Ada"`) || !strings.Contains(rec.msg, "queued *mailtest_test.receipt") {
			t.Errorf("%s: the failure does not list what was sent:\n%s", name, rec.msg)
		}
	}
}
