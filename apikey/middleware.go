package apikey

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"lemmego.org/app"
)

const contextKey = "apikey.key"

// touchEvery is how often a key's last use is written: once a minute is
// precise enough to show "used 3 minutes ago" without a write per call.
const touchEvery = time.Minute

// MiddlewareOptions configures Middleware.
type MiddlewareOptions struct {
	// StoreFor is the store, resolved per application. Required.
	StoreFor func(app.App) (Store, error)
	// Scope, when set, is the scope a key must belong to on this request:
	// a tenant's key is refused on another tenant's host. False refuses.
	Scope func(app.Context) (string, bool)
}

// Middleware authenticates a request by the key in its Authorization:
// Bearer header and puts it on the request (FromContext). No key, a key
// this package didn't make, an unknown or revoked key, or one from another
// scope answers 401 with a JSON message; the handler never runs.
func Middleware(opts MiddlewareOptions) app.Handler {
	return func(c app.Context) error {
		scheme, plaintext, _ := strings.Cut(c.Request().Header.Get("Authorization"), " ")
		if !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(plaintext) == "" {
			return unauthorized(c, "Send your API key as Authorization: Bearer <key>.")
		}
		store, err := opts.StoreFor(c.App())
		if err != nil {
			return err
		}
		key, err := Verify(c.RequestContext(), store, strings.TrimSpace(plaintext))
		switch {
		case errors.Is(err, ErrRevoked):
			return unauthorized(c, "This API key was revoked.")
		case errors.Is(err, ErrNotFound), errors.Is(err, ErrMalformed):
			return unauthorized(c, "This API key is not valid.")
		case err != nil:
			return err
		}
		if opts.Scope != nil {
			if scope, ok := opts.Scope(c); !ok || scope != key.Scope {
				return unauthorized(c, "This API key is not valid here.")
			}
		}
		now := time.Now().UTC()
		if key.LastUsedAt == nil || now.Sub(*key.LastUsedAt) >= touchEvery {
			if err := store.Touch(c.RequestContext(), key.ID, now); err != nil {
				slog.Warn("apikey: record use", "key", key.Lookup, "error", err)
			}
		}
		c.Set(contextKey, key)
		return c.Next()
	}
}

// FromContext is the key a request was authenticated with.
func FromContext(c app.Context) (*Key, bool) {
	key, ok := c.Get(contextKey).(*Key)
	return key, ok && key != nil
}

// Require refuses, with 403, a request whose key lacks an ability. Use it
// after Middleware: Require("write") on the routes that change things.
func Require(ability string) app.Handler {
	return func(c app.Context) error {
		key, ok := FromContext(c)
		if !ok {
			return unauthorized(c, "Send your API key as Authorization: Bearer <key>.")
		}
		if !key.Can(ability) {
			return c.SetStatus(http.StatusForbidden).JSON(app.M{"message": "This API key may not " + ability + "."})
		}
		return c.Next()
	}
}

func unauthorized(c app.Context, message string) error {
	c.SetHeader("WWW-Authenticate", `Bearer realm="api"`)
	return c.SetStatus(http.StatusUnauthorized).JSON(app.M{"message": message})
}
