package mailtest

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"lemmego.org/app"
	"lemmego.org/mail"
)

// FakeMailer records the mail an application sends and queues, by the
// Mailable it was built from and the message it became.
type FakeMailer struct {
	t   testing.TB
	box *outbox
}

// outbox is what a FakeMailer and its WithT views share.
type outbox struct {
	mu   sync.Mutex
	sent []mail.Outgoing // every message, in order
}

// Fake makes a's mailer record every message instead of sending or queueing
// it, until the test ends:
//
//	mails := mailtest.Fake(a)
//	a.Post("/register").JSON(in).Send().AssertStatus(201)
//	mails.AssertSent[*mailables.Welcome](func(m *mailables.Welcome) bool { return m.Name == "Ada" })
//	msg := mails.AssertSentTo("ada@example.com")
//
// Each message is built as it would be — rendered, the sender and a
// Message-ID applied, validated — so a template error or a missing recipient
// still fails the request that sent it. It works through the mailer's own
// hook (mail.Mailer.Intercept), so mail.Send, mail.Queue and a *mail.Mailer
// held directly all reach it. The application must have a mailer (the mail
// provider).
//
// a is an *apptest.App, or anything else with the application and the test.
func Fake(a interface {
	App() app.App
	T() *testing.T
}) *FakeMailer {
	t := a.T()
	t.Helper()
	mailer, ok := mail.Get(a.App())
	if !ok || mailer == nil {
		t.Fatal("mailtest: the application has no mailer to fake — register the mail provider")
	}
	f := &FakeMailer{t: t, box: &outbox{}}
	restore := mailer.Intercept(func(_ context.Context, out mail.Outgoing) error {
		f.box.mu.Lock()
		f.box.sent = append(f.box.sent, out)
		f.box.mu.Unlock()
		return nil
	})
	t.Cleanup(restore)
	return f
}

// WithT is the same fake reporting its assertions to t — a subtest's, when
// several share one App.
func (f *FakeMailer) WithT(t testing.TB) *FakeMailer { return &FakeMailer{t: t, box: f.box} }

// Sent returns every message, sent or queued, in order.
func (f *FakeMailer) Sent() []mail.Outgoing {
	f.box.mu.Lock()
	defer f.box.mu.Unlock()
	return append([]mail.Outgoing(nil), f.box.sent...)
}

// Messages returns every message, sent or queued, in order.
func (f *FakeMailer) Messages() []*mail.Message {
	sent := f.Sent()
	out := make([]*mail.Message, len(sent))
	for i, o := range sent {
		out[i] = o.Message
	}
	return out
}

// To returns the messages addressed to addr — in To, Cc or Bcc, compared
// without regard to case — in order.
func (f *FakeMailer) To(addr string) []*mail.Message {
	var out []*mail.Message
	for _, o := range f.Sent() {
		if addressedTo(o.Message, addr) {
			out = append(out, o.Message)
		}
	}
	return out
}

func addressedTo(m *mail.Message, addr string) bool {
	for _, r := range m.Recipients() {
		if strings.EqualFold(r, addr) {
			return true
		}
	}
	return false
}

// Count is how many messages were sent or queued.
func (f *FakeMailer) Count() int {
	f.box.mu.Lock()
	defer f.box.mu.Unlock()
	return len(f.box.sent)
}

// Reset forgets every message recorded so far.
func (f *FakeMailer) Reset() {
	f.box.mu.Lock()
	f.box.sent = nil
	f.box.mu.Unlock()
}

// Mailables returns the Mailables of type M that were sent or queued, in
// order.
func (f *FakeMailer) Mailables[M mail.Mailable]() []M {
	return mailablesOf[M](f.Sent(), false, nil)
}

func mailablesOf[M mail.Mailable](sent []mail.Outgoing, queuedOnly bool, preds []func(M) bool) []M {
	var out []M
	for _, o := range sent {
		if queuedOnly && !o.Queued {
			continue
		}
		m, ok := o.Mailable.(M)
		if !ok {
			continue
		}
		matched := true
		for _, pred := range preds {
			if !pred(m) {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, m)
		}
	}
	return out
}

func nameOf[M any]() string {
	var zero M
	return fmt.Sprintf("%T", zero)
}

func predicateNote(n int) string {
	if n == 0 {
		return ""
	}
	return " matching the predicates"
}

// AssertSent fails the test unless a Mailable of type M was sent or queued —
// and, given predicates, one that satisfies them all — and returns the first.
func (f *FakeMailer) AssertSent[M mail.Mailable](preds ...func(M) bool) M {
	f.t.Helper()
	found := mailablesOf(f.Sent(), false, preds)
	if len(found) == 0 {
		f.t.Fatalf("mailtest: no %s was sent%s\n%s", nameOf[M](), predicateNote(len(preds)), f.describe())
	}
	return found[0]
}

// AssertQueued is AssertSent for mail that was queued (mail.Queue) rather
// than sent on the request.
func (f *FakeMailer) AssertQueued[M mail.Mailable](preds ...func(M) bool) M {
	f.t.Helper()
	found := mailablesOf(f.Sent(), true, preds)
	if len(found) == 0 {
		f.t.Fatalf("mailtest: no %s was queued%s\n%s", nameOf[M](), predicateNote(len(preds)), f.describe())
	}
	return found[0]
}

// AssertNotSent fails the test if a Mailable of type M (matching the
// predicates, given any) was sent or queued.
func (f *FakeMailer) AssertNotSent[M mail.Mailable](preds ...func(M) bool) {
	f.t.Helper()
	if found := mailablesOf(f.Sent(), false, preds); len(found) > 0 {
		f.t.Fatalf("mailtest: %s was sent %d times%s, want none\n%s", nameOf[M](), len(found), predicateNote(len(preds)), f.describe())
	}
}

// AssertNothingSent fails the test if any message was sent or queued.
func (f *FakeMailer) AssertNothingSent() {
	f.t.Helper()
	if f.Count() > 0 {
		f.t.Fatalf("mailtest: want no mail\n%s", f.describe())
	}
}

// AssertCount fails the test unless exactly n messages were sent or queued.
func (f *FakeMailer) AssertCount(n int) {
	f.t.Helper()
	if got := f.Count(); got != n {
		f.t.Fatalf("mailtest: %d messages were sent, want %d\n%s", got, n, f.describe())
	}
}

// AssertSentTo fails the test unless a message was addressed to addr (To, Cc
// or Bcc, compared without regard to case), and returns the first, to
// inspect its Subject, HTML, Text and Attachments.
func (f *FakeMailer) AssertSentTo(addr string) *mail.Message {
	f.t.Helper()
	found := f.To(addr)
	if len(found) == 0 {
		f.t.Fatalf("mailtest: nothing was sent to %s\n%s", addr, f.describe())
	}
	return found[0]
}

func (f *FakeMailer) describe() string {
	sent := f.Sent()
	if len(sent) == 0 {
		return "nothing was sent"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "sent (%d):", len(sent))
	for _, o := range sent {
		how := "sent"
		if o.Queued {
			how = "queued"
		}
		what := "a message"
		if o.Mailable != nil {
			what = fmt.Sprintf("%T", o.Mailable)
		}
		fmt.Fprintf(&b, "\n  %s %s to %s: %q", how, what, strings.Join(o.Message.Recipients(), ", "), o.Message.Subject)
	}
	return b.String()
}
