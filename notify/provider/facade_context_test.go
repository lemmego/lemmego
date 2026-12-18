package provider_test

import (
	"context"
	"testing"

	"lemmego.org/app"
	"lemmego.org/notify"
	"lemmego.org/notify/notifytest"
	"lemmego.org/notify/provider"
)

type pinged struct{}

func (pinged) Via(notify.Notifiable) []string { return []string{"database"} }

// notify.Send delivers through the notifier of the application on the
// context, so two applications in one process — two tests in parallel —
// never deliver through each other's channels, and one sharing its process
// does not replace the process-wide notifier.
func TestSendUsesTheNotifierOfTheContextsApplication(t *testing.T) {
	previous := notify.Global()
	notify.SetGlobal(nil)
	t.Cleanup(func() { notify.SetGlobal(previous) })

	boot := func() (app.AppEngine, *notifytest.Recorder) {
		recorder := notifytest.NewRecorder("database")
		a := app.Configure(app.WithSharedProcess())
		a.WithProviders([]app.Provider{&provider.Provider{Channels: []notify.Channel{recorder}}})
		if err := a.Boot(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = a.Shutdown(context.Background()) })
		return a, recorder
	}
	one, recOne := boot()
	two, recTwo := boot()

	to := notifytest.User{ID: "1"}
	if err := notify.Send(app.ContextWithApp(context.Background(), two), to, pinged{}); err != nil {
		t.Fatal(err)
	}
	if recOne.Count() != 0 || recTwo.Count() != 1 {
		t.Errorf("deliveries: first application %d, second %d; want 0 and 1", recOne.Count(), recTwo.Count())
	}
	if n, _ := provider.Get(one); notify.Global() != n {
		t.Error("the first application sharing the process did not fill the empty process-wide slot")
	}
	if err := notify.Send(app.ContextWithApp(context.Background(), app.Configure()), to, pinged{}); err != notify.ErrNoNotifier {
		t.Errorf("Send through an application with no notifier = %v, want ErrNoNotifier", err)
	}
}
