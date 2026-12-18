package plugins

import (
	"github.com/lemmego/lemmego/internal/billing"
	"lemmego.org/app"
	"lemmego.org/db"
	"lemmego.org/pay"
	paystripe "lemmego.org/pay/stripe"
)

// Pay registers one hosted checkout and one webhook.
//
// Thin on purpose: the expensive mistakes in billing are not in the API
// calls, they are in what the application believes afterwards. See
// internal/billing, which is the half this module cannot write for you.
//
// app.Lazy, because the gateway is built with its keys and the keys are
// STRIPE_* in this application's environment, which is read only once the
// application is configured.
func Pay() app.Provider {
	return app.Lazy(func(c *app.ConfigContext) app.Provider {
		env := c.Env()
		return &pay.Provider{
			Gateway: paystripe.New(paystripe.Config{
				SecretKey: env.String("STRIPE_SECRET_KEY", ""),
			}),

			// A function, because the provider list is built before the
			// container exists and the store needs a connection.
			Store: func(a app.App) pay.Store {
				conn, ok := db.Resolve(a)
				if !ok {
					// Nil rather than a panic: the provider reports a missing
					// store with its own message, which names the field.
					return nil
				}
				return billing.New(conn)
			},

			// Two secrets, so one can be rotated without an interval in which
			// events are refused — and a refused event is money moving with
			// nothing recording it.
			Secrets: []string{
				env.String("STRIPE_WEBHOOK_SECRET", ""),
				env.String("STRIPE_WEBHOOK_SECRET_PREVIOUS", ""),
			},

			// Livemode is deliberately unset: it is derived from the secret
			// key's own prefix, so a flag here cannot disagree with the key
			// actually in use.
		}
	})
}
