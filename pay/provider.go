package pay

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"

	"lemmego.org/app"
)

// Provider builds the application's Billing. Built with app.Lazy, it reads
// its keys from the application's environment in the configure phase:
//
//	app.Lazy(func(c *app.ConfigContext) app.Provider {
//	    env := c.Env()
//	    return &pay.Provider{
//	        Gateway: stripe.New(stripe.Config{SecretKey: env.String("STRIPE_SECRET_KEY", "")}),
//	        Store:   &billing.Store{},
//	        Secrets: env.List("STRIPE_WEBHOOK_SECRET", nil),
//	    }
//	})
//
// With no Gateway, every paid path refuses with ErrNoGateway and the rest of
// the application runs. That default matters for a development boot and for
// tests: an application whose home page will not render without Stripe
// credentials is one nobody can contribute to.
type Provider struct {
	// Gateway is the payment processor. Nil disables paid features.
	Gateway Gateway
	// Revenue is the read-only revenue capability, when the gateway has one.
	// Separate from Gateway so an application can charge without being able
	// to read anybody's books.
	Revenue RevenueReader
	// Store builds the persistence webhook-driven state lands in. Required
	// whenever Gateway is set: a gateway with no store takes money and
	// records nothing.
	//
	// A function, like seo.Provider.Sources, because the provider list is
	// built before the container exists and a store needs a connection.
	Store func(a app.App) Store
	// Secrets are the webhook signing secrets. More than one during a
	// rotation.
	Secrets []string
	// Livemode declares which mode this process is in. Left unset it is
	// derived from the gateway, which is strictly better than configuring it:
	// a flag that can disagree with the key in use eventually does, and the
	// failure is a test-mode event granting a real subscription.
	Livemode *bool

	// installed is the Billing Provide made the process-wide one.
	installed atomic.Pointer[Billing]
}

// Shutdown removes the process-wide Billing if it is the one this provider
// installed, so a later application in the process can install its own.
func (p *Provider) Shutdown(context.Context) error {
	if b := p.installed.Swap(nil); b != nil {
		global.CompareAndSwap(b, nil)
	}
	return nil
}

func (p *Provider) Provide(a *app.ProviderContext) error {
	store := p.store(a)

	if p.Gateway == nil {
		slog.Info("pay: no gateway is configured, so paid features are disabled")
		billing := New(nil, store)
		if err := a.Register(billing); err != nil {
			return err
		}
		p.installGlobal(a, billing)
		return nil
	}

	if store == nil {
		// A warning and not an error, because refusing to boot takes the
		// whole application down over a feature most requests never touch.
		// The webhook endpoint then answers 500 and Stripe retries, which is
		// the correct behaviour for "the event was real and we did not record
		// it" — the events wait rather than being lost.
		slog.Error("pay: a gateway is configured with no store, so verified webhooks cannot be recorded")
	}

	live := false
	if p.Livemode != nil {
		live = *p.Livemode
	} else if detector, ok := p.Gateway.(interface{ Livemode() bool }); ok {
		live = detector.Livemode()
	}

	if len(p.Secrets) == 0 || allEmpty(p.Secrets) {
		// Stated loudly. With no secret, VerifySignature refuses everything,
		// so the endpoint is closed rather than open — but the symptom is
		// "subscriptions never activate", which is a long way from its cause.
		slog.Error("pay: no webhook signing secret is configured, so every delivery will be refused")
	}

	billing := New(p.Gateway, store,
		WithSecrets(p.Secrets...),
		WithRevenueReader(p.Revenue),
		WithLivemode(live),
	)
	if err := a.Register(billing); err != nil {
		return err
	}
	p.installGlobal(a, billing)
	return nil
}

// installGlobal makes billing the process-wide one; an application that
// shares its process (apptest) only fills an empty slot. See
// app.WithSharedProcess.
func (p *Provider) installGlobal(a app.App, billing *Billing) {
	if !app.SharesProcess(a) {
		SetGlobal(billing)
		p.installed.Store(billing)
		return
	}
	if global.CompareAndSwap(nil, billing) {
		p.installed.Store(billing)
	}
}

func (p *Provider) store(a app.App) Store {
	if p.Store == nil {
		return nil
	}
	return p.Store(a)
}

func allEmpty(values []string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return false
		}
	}
	return true
}
