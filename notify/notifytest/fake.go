package notifytest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"lemmego.org/app"
	"lemmego.org/notify"
)

// Notified is one notification sent to one recipient while notifications
// were faked, and the channels Via named for it.
type Notified struct {
	To           notify.Notifiable
	Notification notify.Notification
	Channels     []string
}

// FakeNotifier records the notifications an application sends, per
// recipient and channel.
type FakeNotifier struct {
	t   testing.TB
	log *notifiedLog
}

type notifiedLog struct {
	mu   sync.Mutex
	sent []Notified
}

// Fake makes a's notifier record every notification instead of delivering
// it — on every channel, the database channel included, so no row is written
// — until the test ends:
//
//	sent := notifytest.Fake(a)
//	a.Post("/posts/1/comments").ActingAs(reader).JSON(in).Send().AssertStatus(201)
//	sent.AssertSentTo[*notifications.NewComment](author)
//	sent.AssertSentOn[*notifications.NewComment](author, database.Name)
//
// A channel Via names that is not wired still fails the send, as it would in
// production. It works through the notifier's own hook
// (notify.Notifier.Intercept), so notify.Send, SendTo and a *notify.Notifier
// held directly all reach it. The application must have a notifier (the
// notify provider).
//
// a is an *apptest.App, or anything else with the application and the test.
func Fake(a interface {
	App() app.App
	T() *testing.T
}) *FakeNotifier {
	t := a.T()
	t.Helper()
	notifier, ok := app.Lookup[*notify.Notifier](a.App())
	if !ok || notifier == nil {
		t.Fatal("notifytest: the application has no notifier to fake — register the notify provider")
	}
	f := &FakeNotifier{t: t, log: &notifiedLog{}}
	restore := notifier.Intercept(func(_ context.Context, to notify.Notifiable, n notify.Notification, channels []string) error {
		f.log.mu.Lock()
		f.log.sent = append(f.log.sent, Notified{To: to, Notification: n, Channels: slices.Clone(channels)})
		f.log.mu.Unlock()
		return nil
	})
	t.Cleanup(restore)
	return f
}

// WithT is the same fake reporting its assertions to t — a subtest's, when
// several share one App.
func (f *FakeNotifier) WithT(t testing.TB) *FakeNotifier { return &FakeNotifier{t: t, log: f.log} }

// Sent returns every notification, one per recipient, in order.
func (f *FakeNotifier) Sent() []Notified {
	f.log.mu.Lock()
	defer f.log.mu.Unlock()
	return append([]Notified(nil), f.log.sent...)
}

// Count is how many notifications were sent, one per recipient.
func (f *FakeNotifier) Count() int {
	f.log.mu.Lock()
	defer f.log.mu.Unlock()
	return len(f.log.sent)
}

// Reset forgets every notification recorded so far.
func (f *FakeNotifier) Reset() {
	f.log.mu.Lock()
	f.log.sent = nil
	f.log.mu.Unlock()
}

func sameRecipient(a, b notify.Notifiable) bool {
	if a == nil || b == nil {
		return a == b
	}
	ak, ai := a.NotifiableKey()
	bk, bi := b.NotifiableKey()
	return ak == bk && ai == bi
}

// sentTo is every notification of type N to `to` (any recipient when to is
// nil) on channel (any when ""), matching preds.
func sentTo[N notify.Notification](sent []Notified, to notify.Notifiable, channel string, preds []func(N) bool) []N {
	var out []N
	for _, s := range sent {
		if to != nil && !sameRecipient(s.To, to) {
			continue
		}
		if channel != "" && !slices.Contains(s.Channels, channel) {
			continue
		}
		n, ok := s.Notification.(N)
		if !ok {
			continue
		}
		matched := true
		for _, pred := range preds {
			if !pred(n) {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, n)
		}
	}
	return out
}

func notificationName[N any]() string {
	var zero N
	return fmt.Sprintf("%T", zero)
}

func recipientName(to notify.Notifiable) string {
	kind, id := to.NotifiableKey()
	return kind + ":" + id
}

func predicateNote(n int) string {
	if n == 0 {
		return ""
	}
	return " matching the predicates"
}

// AssertSentTo fails the test unless a notification of type N was sent to
// `to` — the same NotifiableKey — and, given predicates, one that satisfies
// them all; it returns the first.
func (f *FakeNotifier) AssertSentTo[N notify.Notification](to notify.Notifiable, preds ...func(N) bool) N {
	f.t.Helper()
	found := sentTo(f.Sent(), to, "", preds)
	if len(found) == 0 {
		f.t.Fatalf("notifytest: no %s was sent to %s%s\n%s", notificationName[N](), recipientName(to), predicateNote(len(preds)), f.describe())
	}
	return found[0]
}

// AssertSentOn is AssertSentTo for a notification whose Via named channel
// for that recipient — database.Name, mail.Name, or a channel of your own.
func (f *FakeNotifier) AssertSentOn[N notify.Notification](to notify.Notifiable, channel string, preds ...func(N) bool) N {
	f.t.Helper()
	found := sentTo(f.Sent(), to, channel, preds)
	if len(found) == 0 {
		f.t.Fatalf("notifytest: no %s was sent to %s on %q%s\n%s", notificationName[N](), recipientName(to), channel, predicateNote(len(preds)), f.describe())
	}
	return found[0]
}

// AssertNotSentTo fails the test if a notification of type N (matching the
// predicates, given any) was sent to `to`.
func (f *FakeNotifier) AssertNotSentTo[N notify.Notification](to notify.Notifiable, preds ...func(N) bool) {
	f.t.Helper()
	if found := sentTo(f.Sent(), to, "", preds); len(found) > 0 {
		f.t.Fatalf("notifytest: %s was sent to %s %d times%s, want none\n%s", notificationName[N](), recipientName(to), len(found), predicateNote(len(preds)), f.describe())
	}
}

// AssertSentTimes fails the test unless notifications of type N were sent
// exactly n times, to anyone — one per recipient.
func (f *FakeNotifier) AssertSentTimes[N notify.Notification](n int) {
	f.t.Helper()
	if got := len(sentTo[N](f.Sent(), nil, "", nil)); got != n {
		f.t.Fatalf("notifytest: %s was sent %d times, want %d\n%s", notificationName[N](), got, n, f.describe())
	}
}

// AssertNothingSent fails the test if any notification was sent.
func (f *FakeNotifier) AssertNothingSent() {
	f.t.Helper()
	if f.Count() > 0 {
		f.t.Fatalf("notifytest: want no notifications\n%s", f.describe())
	}
}

// AssertCount fails the test unless exactly n notifications were sent, of any
// type, one per recipient.
func (f *FakeNotifier) AssertCount(n int) {
	f.t.Helper()
	if got := f.Count(); got != n {
		f.t.Fatalf("notifytest: %d notifications were sent, want %d\n%s", got, n, f.describe())
	}
}

func (f *FakeNotifier) describe() string {
	sent := f.Sent()
	if len(sent) == 0 {
		return "nothing was sent"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "sent (%d):", len(sent))
	for _, s := range sent {
		fmt.Fprintf(&b, "\n  %T to %s via %s", s.Notification, recipientName(s.To), strings.Join(s.Channels, ", "))
	}
	return b.String()
}
