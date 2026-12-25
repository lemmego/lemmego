package signedurl

import (
	"context"
	"fmt"
	"time"

	"lemmego.org/app"
)

// Route returns the absolute URL of the route named name, signed with the
// application's APP_KEY and valid for ttl:
//
//	link, err := signedurl.Route(c, "newsletter.unsubscribe", 7*24*time.Hour, sub.ID)
//
// ctx is any context the application hands out — a request (c itself), a
// job, a command — and params fill the route's placeholders as app.URL's do,
// an app.Query last included. Protect the route with Middleware. The link
// expires ttl after now by the application's clock (app.Now).
func Route(ctx context.Context, name string, ttl time.Duration, params ...any) (string, error) {
	link, err := app.URL(ctx, name, params...)
	if err != nil {
		return "", err
	}
	cfg := app.ConfigFrom(ctx)
	if cfg == nil || cfg.Key == "" {
		return "", fmt.Errorf("signedurl: route %q: %w (APP_KEY is not set)", name, ErrNoSecret)
	}
	return Sign(link, []byte(cfg.Key), app.Now(ctx).Add(ttl))
}
