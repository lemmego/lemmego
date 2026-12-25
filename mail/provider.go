package mail

import (
	"context"
	"log/slog"
	"sync/atomic"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/tasker"
	"lemmego.org/tasker/queue"
)

// Provider builds the mailer and registers the job queued mail travels on.
//
//	&mail.Provider{}
//
// What it sends through, and from whom, is *mail.Config, read from MAIL_* in
// the configure phase. With no MAIL_MAILER and no MAIL_HOST, mail is written
// to the log rather than sent. That default is deliberate: the alternative is
// a framework that emails real people from somebody's laptop the first time a
// test fixture is seeded. To send, import the transports and name one:
//
//	import _ "lemmego.org/mail/transports"
//
//	MAIL_MAILER=smtp MAIL_HOST=smtp.example.com …
type Provider struct {
	// Configure changes the mail configuration after it is read from MAIL_*
	// and before it is validated:
	//
	//	&mail.Provider{Configure: func(cfg *mail.Config, c *app.ConfigContext) {
	//	    cfg.From = mail.Address{Name: "Productshore", Email: "hello@productshore.com"}
	//	}}
	Configure func(cfg *Config, c *app.ConfigContext)

	// Transport overrides the configured one, whatever MAIL_MAILER says.
	// Tests pass mailtest.Recorder.
	Transport Transport
	// Renderer overrides the template renderer.
	Renderer Renderer
	// Locale says which language a message is written in, by naming a
	// subdirectory of Templates: a body at resources/mail/fr/matched.gohtml
	// is used for "fr", and anything untranslated falls back to the base
	// directory per template.
	//
	// lemmego.org/i18n's LocaleOf satisfies this, which is the whole
	// reason the type is func(context.Context) string and not an interface:
	// this module carries no translator and no CLDR tables, and an
	// application that wires mail and translates nothing pays for neither.
	//
	// Left nil, nothing is looked up.
	Locale func(Context) string

	// installed is the mailer Provide made the process-wide one, which
	// Shutdown removes if it is still installed.
	installed atomic.Pointer[Mailer]
}

// Shutdown removes the process-wide mailer if it is the one this provider
// installed, so a later application in the process can install its own.
func (p *Provider) Shutdown(context.Context) error {
	if m := p.installed.Swap(nil); m != nil {
		global.CompareAndSwap(m, nil)
	}
	return nil
}

// LoadConfig resolves the application's *mail.Config in the configure
// phase, over defaults taken from the application: its name is the sender's
// name, and outside production the log transport writes bodies.
func (p *Provider) LoadConfig(c *app.ConfigContext) {
	appCfg := c.App()
	cfg := app.ResolveConfig(c, "mail", func(env *config.Env) Config {
		return readEnv(env, defaultsFor(appCfg.Name, appCfg.InProduction()))
	}, p.Configure)
	cfg.Templates = appCfg.Path(cfg.Templates)
}

func (p *Provider) Provide(a *app.ProviderContext) error {
	cfg, err := app.RequireConfig[Config](a, "mail")
	if err != nil {
		return err
	}

	renderer := p.Renderer
	if renderer == nil {
		renderer = NewRenderer(cfg.Templates)
	}

	var opts []Option
	if p.Locale != nil {
		opts = append(opts, WithLocale(p.Locale))
	}

	transport := p.Transport
	if transport == nil {
		built, err := NewTransport(cfg)
		if err != nil {
			return err
		}
		transport = built
		if cfg.Mailer == LogMailer && a.InProduction() {
			slog.Warn("mail: MAIL_MAILER is log, so mail is being written to the log instead of sent; " +
				"name a transport in MAIL_MAILER and import lemmego.org/mail/transports")
		}
	}

	mailer := New(transport, renderer, cfg.From, opts...)
	if err := a.Register(mailer); err != nil {
		return err
	}
	// The process-wide fallback; one that shares its process (apptest) only
	// fills an empty slot. See app.WithSharedProcess.
	if !app.SharesProcess(a) {
		SetGlobal(mailer)
		p.installed.Store(mailer)
	} else if global.CompareAndSwap(nil, mailer) {
		p.installed.Store(mailer)
	}

	// Registered on every process, worker included: a worker needs the
	// factory to rebuild the job, and the same provider list boots both.
	queue.RegisterJob(JobName, func() tasker.Job { return &sendJob{} })
	return nil
}

// Provides declares the mailer this provider registers.
func (p *Provider) Provides() []app.Key {
	return []app.Key{app.KeyOf[*Mailer]()}
}
