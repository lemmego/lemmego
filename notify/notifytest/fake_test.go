package notifytest_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"

	"lemmego.org/apptest"
	"lemmego.org/notify"
	"lemmego.org/notify/notifytest"
	notifyprovider "lemmego.org/notify/provider"
)

type newComment struct{ PostID int }

func (newComment) Via(notify.Notifiable) []string { return []string{"database", "mail"} }

type digest struct{}

func (digest) Via(notify.Notifiable) []string { return []string{"mail"} }

type texted struct{}

func (texted) Via(notify.Notifiable) []string { return []string{"sms"} }

func boot(t *testing.T) (*apptest.App, *notifytest.Recorder, *notifytest.Recorder) {
	t.Helper()
	database, mailbox := notifytest.NewRecorder("database"), notifytest.NewRecorder("mail")
	a := apptest.New(t, apptest.WithProviders(&notifyprovider.Provider{Channels: []notify.Channel{database, mailbox}}))
	return a, database, mailbox
}

var (
	ada   = notifytest.User{ID: "1"}
	grace = notifytest.User{ID: "2"}
)

func TestNotificationsAreRecordedNotDelivered(t *testing.T) {
	a, database, mailbox := boot(t)
	sent := notifytest.Fake(a)
	ctx := a.Ctx()

	if err := notify.Send(ctx, ada, newComment{PostID: 7}); err != nil {
		t.Fatal(err)
	}
	if err := notify.SendTo(ctx, []notify.Notifiable{ada, grace}, digest{}); err != nil {
		t.Fatal(err)
	}

	n := sent.AssertSentTo[newComment](ada, func(n newComment) bool { return n.PostID == 7 })
	if n.PostID != 7 {
		t.Fatalf("AssertSentTo returned %+v", n)
	}
	sent.AssertSentOn[newComment](ada, "database")
	sent.AssertSentOn[newComment](ada, "mail")
	sent.AssertSentTo[digest](grace)
	sent.AssertNotSentTo[newComment](grace)
	sent.AssertSentTimes[digest](2)
	sent.AssertCount(3)
	if database.Count()+mailbox.Count() != 0 {
		t.Fatalf("the channels delivered %d and %d while notifications were faked", database.Count(), mailbox.Count())
	}

	// A channel nobody wired still fails the send, as it would for real.
	if err := notify.Send(ctx, ada, texted{}); !errors.Is(err, notify.ErrNoChannel) {
		t.Fatalf("a notification on an unwired channel answered %v, want ErrNoChannel", err)
	}
	sent.AssertNotSentTo[texted](ada)
}

func TestNothingSent(t *testing.T) {
	a, _, _ := boot(t)
	notifytest.Fake(a).AssertNothingSent()
}

// The channels deliver again once the test that faked them ends.
func TestTheChannelsAreRestored(t *testing.T) {
	var notifier *notify.Notifier
	var mailbox *notifytest.Recorder
	t.Run("fakes", func(t *testing.T) {
		var a *apptest.App
		a, _, mailbox = boot(t)
		notifier, _ = notify.From(a.Ctx())
		notifytest.Fake(a)
	})
	if err := notifier.Send(context.Background(), ada, digest{}); err != nil {
		t.Fatal(err)
	}
	if mailbox.Count() != 1 {
		t.Fatalf("after the fake's test ended the mail channel delivered %d, want 1", mailbox.Count())
	}
}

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
	a, _, _ := boot(t)
	sent := notifytest.Fake(a)
	if err := notify.Send(a.Ctx(), ada, newComment{PostID: 7}); err != nil {
		t.Fatal(err)
	}
	for name, assertion := range map[string]func(*notifytest.FakeNotifier){
		"sent to": func(f *notifytest.FakeNotifier) { f.AssertSentTo[newComment](grace) },
		"matching": func(f *notifytest.FakeNotifier) {
			f.AssertSentTo[newComment](ada, func(n newComment) bool { return n.PostID == 8 })
		},
		"sent on":      func(f *notifytest.FakeNotifier) { f.AssertSentOn[digest](ada, "mail") },
		"not sent to":  func(f *notifytest.FakeNotifier) { f.AssertNotSentTo[newComment](ada) },
		"times":        func(f *notifytest.FakeNotifier) { f.AssertSentTimes[newComment](2) },
		"nothing sent": func(f *notifytest.FakeNotifier) { f.AssertNothingSent() },
		"count":        func(f *notifytest.FakeNotifier) { f.AssertCount(0) },
	} {
		rec := &recorder{TB: t}
		done := make(chan struct{})
		go func() { defer close(done); assertion(sent.WithT(rec)) }()
		<-done
		if rec.msg == "" {
			t.Errorf("%s: the assertion passed", name)
		} else if !strings.Contains(rec.msg, "notifytest_test.newComment to user:1 via database, mail") {
			t.Errorf("%s: the failure does not list what was sent:\n%s", name, rec.msg)
		}
	}
}
