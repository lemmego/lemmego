package mail

import (
	"context"
	"testing"

	"lemmego.org/app"
)

type coverageMailable struct{}

func (coverageMailable) Build(_ Context, _ Renderer) (*Message, error) {
	return &Message{
		To:      []Address{{Email: "reader@example.test"}},
		Subject: "Coverage",
		Text:    "A complete message",
	}, nil
}

type coverageTransport struct{ messages []*Message }

func (r *coverageTransport) Send(_ Context, message *Message) error {
	r.messages = append(r.messages, message)
	return nil
}

func TestProviderRegistersMailerAndPackageFacadeUsesIt(t *testing.T) {
	previous := Global()
	t.Cleanup(func() { SetGlobal(previous) })

	recorder := &coverageTransport{}
	provider := &Provider{
		Transport: recorder,
		Renderer:  NewRenderer("testdata/mail"),
		Configure: func(cfg *Config, _ *app.ConfigContext) {
			cfg.From = Address{Name: "Lemmego", Email: "hello@example.test"}
		},
	}
	application := app.Configure(app.WithProviders([]app.Provider{provider}))
	if err := application.Boot(); err != nil {
		t.Fatal(err)
	}
	mailer, ok := Get(application)
	if !ok || mailer == nil {
		t.Fatal("Get() did not return the provider's mailer")
	}
	if Global() != mailer || mailer.Transport() != recorder {
		t.Fatal("provider did not install the same mailer globally and in the app")
	}
	if err := Send(context.Background(), coverageMailable{}); err != nil {
		t.Fatalf("Send() = %v", err)
	}
	if got := len(recorder.messages); got != 1 {
		t.Fatalf("transport received %d messages, want 1", got)
	}
	if got := recorder.messages[0].From.Email; got != "hello@example.test" {
		t.Fatalf("default sender = %q", got)
	}
	if err := application.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() = %v", err)
	}
}

func TestPackageFacadeReportsMissingMailer(t *testing.T) {
	previous := Global()
	SetGlobal(nil)
	t.Cleanup(func() { SetGlobal(previous) })
	if err := Send(context.Background(), coverageMailable{}); err != ErrNoMailer {
		t.Fatalf("Send() without a provider = %v, want ErrNoMailer", err)
	}
}
