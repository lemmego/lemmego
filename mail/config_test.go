package mail_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/mail"
	"lemmego.org/mail/mailtest"
	"lemmego.org/mail/smtp"
	_ "lemmego.org/mail/transports"
)

func problemKeys(t *testing.T, err error) map[string]config.Problem {
	t.Helper()
	keys := map[string]config.Problem{}
	if err == nil {
		return keys
	}
	var problems config.Problems
	if !errors.As(err, &problems) {
		t.Fatalf("error = %T %v, want config.Problems", err, err)
	}
	for _, p := range problems {
		keys[p.Key] = p
	}
	return keys
}

// With nothing set, mail goes to the log — with bodies, because outside
// production the log is the only inbox there is.
func TestConfigFromEnvDefaults(t *testing.T) {
	env := config.MapEnv(nil)
	cfg := mail.ConfigFromEnv(env)
	if ps := problemKeys(t, env.Err()); len(ps) != 0 {
		t.Fatalf("problems: %v", ps)
	}
	if cfg != mail.DefaultConfig() {
		t.Errorf("config = %+v\nwant     %+v", cfg, mail.DefaultConfig())
	}
	if cfg.Mailer != "log" || !cfg.LogBodies || cfg.Templates != "resources/mail" || cfg.SMTP.Port != 587 || cfg.SMTP.Timeout != 10*time.Second {
		t.Errorf("defaults = %+v", cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

// Each variable reaches its field.
func TestConfigFromEnvReadsEveryVariable(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"MAIL_MAILER":             "Postmark",
		"MAIL_FROM_NAME":          "Acme",
		"MAIL_FROM_ADDRESS":       "hello@acme.test",
		"MAIL_TEMPLATES":          "views/mail",
		"MAIL_LOG_BODIES":         "false",
		"MAIL_HOST":               "smtp.acme.test",
		"MAIL_PORT":               "2465",
		"MAIL_USERNAME":           "acme",
		"MAIL_PASSWORD":           "hunter2",
		"MAIL_ENCRYPTION":         "ssl",
		"MAIL_EHLO_DOMAIN":        "acme.test",
		"MAIL_TIMEOUT":            "30",
		"MAILGUN_DOMAIN":          "mg.acme.test",
		"MAILGUN_SECRET":          "mg-secret",
		"MAILGUN_ENDPOINT":        "https://api.eu.mailgun.net",
		"POSTMARK_TOKEN":          "pm-token",
		"POSTMARK_MESSAGE_STREAM": "broadcasts",
		"RESEND_KEY":              "re-key",
		"BREVO_API_KEY":           "brevo-key",
	})
	cfg := mail.ConfigFromEnv(env)
	if ps := problemKeys(t, env.Err()); len(ps) != 0 {
		t.Fatalf("problems: %v", ps)
	}
	want := mail.Config{
		Mailer:    "postmark",
		From:      mail.Address{Name: "Acme", Email: "hello@acme.test"},
		Templates: "views/mail",
		LogBodies: false,
		SMTP: mail.SMTPConfig{
			Host: "smtp.acme.test", Port: 2465, Username: "acme", Password: "hunter2",
			Encryption: "tls", EHLODomain: "acme.test", Timeout: 30 * time.Second,
		},
		Mailgun:  mail.MailgunConfig{Domain: "mg.acme.test", Secret: "mg-secret", Endpoint: "https://api.eu.mailgun.net"},
		Postmark: mail.PostmarkConfig{Token: "pm-token", MessageStream: "broadcasts"},
		Resend:   mail.ResendConfig{Key: "re-key"},
		Brevo:    mail.BrevoConfig{APIKey: "brevo-key"},
	}
	if cfg != want {
		t.Errorf("config = %+v\nwant     %+v", cfg, want)
	}
}

// A relay named is a relay meant: with no MAIL_MAILER, MAIL_HOST selects
// smtp, which is what a project did before MAIL_MAILER existed.
func TestMailHostSelectsSMTP(t *testing.T) {
	cfg := mail.ConfigFromEnv(config.MapEnv(map[string]string{"MAIL_HOST": "smtp.acme.test"}))
	if cfg.Mailer != "smtp" {
		t.Errorf("mailer = %q, want smtp", cfg.Mailer)
	}
	cfg = mail.ConfigFromEnv(config.MapEnv(map[string]string{"MAIL_HOST": "smtp.acme.test", "MAIL_MAILER": "log"}))
	if cfg.Mailer != "log" {
		t.Errorf("mailer = %q, want the log MAIL_MAILER named", cfg.Mailer)
	}
}

// A blank import of a transport's package registers it, which is how
// MAIL_MAILER can name it.
func TestBlankImportsRegisterTheTransports(t *testing.T) {
	registered := strings.Join(mail.Transports(), ",")
	if registered != "brevo,log,mailgun,postmark,resend,smtp" {
		t.Errorf("registered = %s", registered)
	}
}

// An unknown MAIL_MAILER is a problem that lists what is registered. Falling
// back to the log would be quieter and worse: a typo in production would
// write every password reset to a log and send none of them.
func TestAnUnknownMailerIsAProblemListingTheRegisteredOnes(t *testing.T) {
	env := config.MapEnv(map[string]string{"MAIL_MAILER": "sendgrid", "MAIL_ENCRYPTION": "maybe", "MAIL_TIMEOUT": "soon"})
	cfg := mail.ConfigFromEnv(env)
	ps := problemKeys(t, env.Err())
	problem, ok := ps["MAIL_MAILER"]
	if !ok {
		t.Fatalf("no problem for MAIL_MAILER; got %v", ps)
	}
	for _, name := range []string{"log", "smtp", "mailgun", "postmark", "resend", "brevo"} {
		if !strings.Contains(problem.Reason, name) {
			t.Errorf("the problem does not list %s: %q", name, problem.Reason)
		}
	}
	for _, key := range []string{"MAIL_ENCRYPTION", "MAIL_TIMEOUT"} {
		if _, ok := ps[key]; !ok {
			t.Errorf("no problem for %s; got %v", key, ps)
		}
	}
	if cfg.Mailer != "log" {
		t.Errorf("mailer = %q after an unknown name, want the default", cfg.Mailer)
	}

	// A hook naming an unregistered transport is refused by Validate.
	cfg.Mailer = "sendgrid"
	if _, ok := problemKeys(t, cfg.Validate())["MAIL_MAILER"]; !ok {
		t.Error("Validate accepted a transport nobody registered")
	}
}

// A transport missing what it needs fails the boot rather than every send.
func TestValidateRequiresEachTransportsCredentials(t *testing.T) {
	for mailer, keys := range map[string][]string{
		"smtp":     {"MAIL_HOST"},
		"mailgun":  {"MAILGUN_DOMAIN", "MAILGUN_SECRET"},
		"postmark": {"POSTMARK_TOKEN"},
		"resend":   {"RESEND_KEY"},
		"brevo":    {"BREVO_API_KEY"},
	} {
		cfg := mail.DefaultConfig()
		cfg.Mailer = mailer
		ps := problemKeys(t, cfg.Validate())
		for _, key := range keys {
			if _, ok := ps[key]; !ok {
				t.Errorf("%s: no problem for %s; got %v", mailer, key, ps)
			}
		}
	}
}

// defaults < env < Configure < overrides; the sender's name falls back to
// the application's, and the transport MAIL_MAILER names is the one built.
func TestTheProviderResolvesAndBuildsTheConfiguredTransport(t *testing.T) {
	var seen mail.Address
	previous := mail.Global()
	t.Cleanup(func() { mail.SetGlobal(previous) })

	a := app.Configure(
		app.WithEnv(map[string]string{
			"APP_NAME": "Productshore", "MAIL_MAILER": "smtp", "MAIL_HOST": "smtp.acme.test",
			"MAIL_FROM_NAME": "", "MAIL_FROM_ADDRESS": "env@acme.test", "MAIL_TEMPLATES": "",
		}),
		app.WithOverride(func(cfg *mail.Config) { cfg.SMTP.Port = 2525 }),
	)
	a.WithProviders([]app.Provider{&mail.Provider{Configure: func(cfg *mail.Config, _ *app.ConfigContext) {
		seen = cfg.From
		cfg.From.Email = "hook@acme.test"
		cfg.SMTP.Port = 465
	}}})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	if seen != (mail.Address{Name: "Productshore", Email: "env@acme.test"}) {
		t.Errorf("the hook saw %+v, want the app's name and the environment's address", seen)
	}
	cfg := app.Get[*mail.Config](a)
	if cfg.From.Email != "hook@acme.test" || cfg.SMTP.Port != 2525 {
		t.Errorf("resolved = %+v", cfg)
	}
	mailer, _ := mail.Get(a)
	if _, ok := mailer.Transport().(*smtp.Transport); !ok {
		t.Errorf("transport = %T, want smtp", mailer.Transport())
	}
}

// Provider.Transport wins over MAIL_MAILER, which is how a test records
// instead of sending.
func TestProviderTransportOverridesTheConfiguredOne(t *testing.T) {
	previous := mail.Global()
	t.Cleanup(func() { mail.SetGlobal(previous) })
	recorder := mailtest.NewRecorder()
	a := app.Configure(app.WithEnv(map[string]string{"MAIL_MAILER": "resend", "RESEND_KEY": "re-key"}))
	a.WithProviders([]app.Provider{&mail.Provider{Transport: recorder}})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	mailer, _ := mail.Get(a)
	if mailer.Transport() != recorder {
		t.Errorf("transport = %T, want the recorder", mailer.Transport())
	}
}

// A boot with an unknown MAIL_MAILER fails with the problem, before any
// provider runs.
func TestAnUnknownMailerFailsTheBoot(t *testing.T) {
	a := app.Configure(app.WithEnv(map[string]string{"MAIL_MAILER": "carrier-pigeon"}))
	a.WithProviders([]app.Provider{&mail.Provider{}})
	err := a.Boot()
	if _, ok := problemKeys(t, err)["MAIL_MAILER"]; !ok {
		t.Fatalf("boot = %v, want a MAIL_MAILER problem", err)
	}
}
