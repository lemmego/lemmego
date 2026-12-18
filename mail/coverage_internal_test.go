package mail

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/tasker"
)

func bootMail(t *testing.T, providers ...app.Provider) (app.App, error) {
	t.Helper()
	return bootMailWith(t, nil, providers...)
}

func bootMailWith(t *testing.T, env map[string]string, providers ...app.Provider) (app.App, error) {
	t.Helper()
	previous := Global()
	t.Cleanup(func() { SetGlobal(previous) })
	quiet := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))
	t.Cleanup(func() { slog.SetDefault(quiet) })

	application := app.Configure(app.WithEnv(env), app.WithProviders(providers))
	err := application.Boot()
	t.Cleanup(func() { _ = application.Shutdown(context.Background()) })
	return application, err
}

// With nothing set, the provider reads its sender and templates from the
// environment and falls back to the log transport, which is the only safe
// default a framework that might run on a laptop has.
func TestProviderDefaultsComeFromTheEnvironment(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.gohtml"), []byte("<p>Hi</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	application, err := bootMailWith(t, map[string]string{
		"MAIL_TEMPLATES":    dir,
		"MAIL_FROM_NAME":    "Acme",
		"MAIL_FROM_ADDRESS": "hello@acme.test",
		"MAIL_MAILER":       "",
		"MAIL_HOST":         "",
	}, &Provider{Locale: func(Context) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	mailer, _ := Get(application)
	if mailer.from != (Address{Name: "Acme", Email: "hello@acme.test"}) {
		t.Errorf("from = %+v", mailer.from)
	}
	if _, ok := mailer.Transport().(*LogTransport); !ok {
		t.Errorf("transport = %T, want the log transport", mailer.Transport())
	}
	if mailer.locale == nil {
		t.Error("Locale was not passed to the mailer")
	}
	if html, _, err := mailer.renderer.Render("hello", nil); err != nil || html != "<p>Hi</p>" {
		t.Errorf("the renderer does not read MAIL_TEMPLATES: %q, %v", html, err)
	}

	// The job is registered on every process, so a worker can rebuild it.
	factory, ok := tasker.GetRegisteredJob(JobName)
	if !ok {
		t.Fatal("the mail job is not registered")
	}
	if _, ok := factory().(*sendJob); !ok {
		t.Fatalf("the factory builds %T", factory())
	}
}

func TestTwoMailProvidersCannotBothRegister(t *testing.T) {
	transport := &coverageTransport{}
	_, err := bootMail(t,
		&Provider{Transport: transport, Renderer: NewRenderer("testdata/mail")},
		&Provider{Transport: transport, Renderer: NewRenderer("testdata/mail")},
	)
	if err == nil {
		t.Fatal("a second mailer was registered over the first")
	}
}

type failingMailable struct {
	message *Message
	err     error
}

func (f failingMailable) Build(Context, Renderer) (*Message, error) { return f.message, f.err }

func TestBuildFailuresStopASend(t *testing.T) {
	transport := &coverageTransport{}
	mailer := newTestMailer(transport)
	broken := errors.New("template exploded")

	if err := mailer.Send(context.Background(), failingMailable{err: broken}); !errors.Is(err, broken) {
		t.Errorf("Send() = %v, want the build error", err)
	}
	if err := mailer.Send(context.Background(), failingMailable{}); err == nil || !strings.Contains(err.Error(), "built a nil message") {
		t.Errorf("Send() of a nil message = %v", err)
	}
	if err := mailer.Send(context.Background(), failingMailable{message: &Message{Subject: "x"}}); !errors.Is(err, ErrNoRecipient) {
		t.Errorf("Send() of an invalid message = %v", err)
	}
	if len(transport.messages) != 0 {
		t.Fatal("a failed build reached the transport")
	}
}

// plainRenderer has no RenderIn, so it renders the base language whatever
// the locale says — the behaviour an outside Renderer keeps.
type plainRenderer struct{}

func (plainRenderer) Render(name string, _ any) (string, string, error) { return name, name, nil }

func TestALocaleIsIgnoredByARendererThatCannotUseIt(t *testing.T) {
	r := renderIn(plainRenderer{}, "fr")
	if _, ok := r.(plainRenderer); !ok {
		t.Fatalf("renderIn wrapped a renderer with no RenderIn: %T", r)
	}
}

func TestRendererLoadFailures(t *testing.T) {
	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, "bad.gohtml"), []byte("{{ .Unclosed "), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{
		"a malformed glob":    "[",
		"no templates":        t.TempDir(),
		"a broken template":   broken,
		"a missing directory": filepath.Join(t.TempDir(), "absent"),
	} {
		t.Run(name, func(t *testing.T) {
			r := NewRenderer(dir)
			if _, _, err := r.Render("welcome", nil); err == nil {
				t.Error("Render() was accepted")
			}
			if _, _, err := r.(LocaleRenderer).RenderIn("fr", "welcome", nil); err == nil {
				t.Error("RenderIn() was accepted")
			}
		})
	}
}

func TestRenderingAnUnknownTemplateNamesIt(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.gohtml"), []byte("<p>Hi</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := NewRenderer(dir).Render("no-such-template", nil)
	if err == nil || !strings.Contains(err.Error(), "rendering no-such-template") {
		t.Fatalf("Render() = %v", err)
	}
}

func TestAddressListSeparatesShortAddressesOnOneLine(t *testing.T) {
	got := addressList("To", []Address{{Email: "a@x.test"}, {Email: "b@x.test"}})
	if got != "a@x.test, b@x.test" {
		t.Fatalf("addressList() = %q", got)
	}
}
