package mail

import (
	"bytes"
	"log/slog"
	"testing"

	"lemmego.org/app"
)

// bootLogTransport boots a mailer with nothing but the environment given and
// returns the log transport it built.
func bootLogTransport(t *testing.T, env map[string]string) *LogTransport {
	t.Helper()
	previous := Global()
	t.Cleanup(func() { SetGlobal(previous) })
	quiet := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))
	t.Cleanup(func() { slog.SetDefault(quiet) })

	a := app.Configure(app.WithEnv(env), app.WithProviders([]app.Provider{&Provider{}}))
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	mailer, _ := Get(a)
	transport, ok := mailer.Transport().(*LogTransport)
	if !ok {
		t.Fatalf("transport = %T, want the log transport", mailer.Transport())
	}
	return transport
}

// TestTheLogTransportWritesBodiesOutsideProduction is the behaviour that
// matters: in development the log is the only inbox, so a verification email
// whose link is never printed looks like a broken feature. In production the
// links in a body are working credentials and stay out of the log.
func TestTheLogTransportWritesBodiesOutsideProduction(t *testing.T) {
	for _, c := range []struct {
		env  string
		want bool
	}{
		{env: "development", want: true},
		{env: "test", want: true},
		{env: "staging", want: true},
		{env: "production", want: false},
	} {
		t.Run(c.env, func(t *testing.T) {
			transport := bootLogTransport(t, map[string]string{"APP_ENV": c.env, "MAIL_LOG_BODIES": "", "MAIL_MAILER": "", "MAIL_HOST": ""})
			if transport.Bodies != c.want {
				t.Errorf("Bodies = %v in %s, want %v", transport.Bodies, c.env, c.want)
			}
		})
	}
}

// And MAIL_LOG_BODIES overrides it in either direction, which is the escape
// hatch for a staging box that must not log credentials and for a production
// incident where somebody has decided otherwise on purpose.
func TestMailLogBodiesOverridesTheEnvironmentDefault(t *testing.T) {
	if bootLogTransport(t, map[string]string{"APP_ENV": "development", "MAIL_LOG_BODIES": "false", "MAIL_MAILER": "", "MAIL_HOST": ""}).Bodies {
		t.Error("MAIL_LOG_BODIES=false did not turn bodies off in development")
	}
	if !bootLogTransport(t, map[string]string{"APP_ENV": "production", "MAIL_LOG_BODIES": "true", "MAIL_MAILER": "", "MAIL_HOST": ""}).Bodies {
		t.Error("MAIL_LOG_BODIES=true did not turn bodies on in production")
	}
}
