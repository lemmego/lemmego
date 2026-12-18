package mail

import (
	"context"
	"testing"

	"lemmego.org/app"
)

// mail.Send delivers through the mailer of the application on the context,
// so two applications in one process — two tests in parallel — each send
// through their own transport, and one sharing its process does not replace
// the process-wide mailer.
func TestSendUsesTheMailerOfTheContextsApplication(t *testing.T) {
	previous := Global()
	SetGlobal(nil)
	t.Cleanup(func() { SetGlobal(previous) })

	boot := func() (app.AppEngine, *coverageTransport) {
		transport := &coverageTransport{}
		a := app.Configure(app.WithSharedProcess(), app.WithProviders([]app.Provider{&Provider{
			Transport: transport,
			Renderer:  NewRenderer("testdata/mail"),
			Configure: func(cfg *Config, _ *app.ConfigContext) {
				cfg.From = Address{Name: "Lemmego", Email: "hello@example.test"}
			},
		}}))
		if err := a.Boot(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = a.Shutdown(context.Background()) })
		return a, transport
	}
	one, sentOne := boot()
	two, sentTwo := boot()

	if err := Send(app.ContextWithApp(context.Background(), two), coverageMailable{}); err != nil {
		t.Fatal(err)
	}
	if len(sentOne.messages) != 0 || len(sentTwo.messages) != 1 {
		t.Errorf("sent: first application %d, second %d; want 0 and 1", len(sentOne.messages), len(sentTwo.messages))
	}
	if m, _ := Get(one); Global() != m {
		t.Error("the first application sharing the process did not fill the empty process-wide slot")
	}
	if err := Send(app.ContextWithApp(context.Background(), app.Configure()), coverageMailable{}); err != ErrNoMailer {
		t.Errorf("Send through an application with no mailer = %v, want ErrNoMailer", err)
	}
}
