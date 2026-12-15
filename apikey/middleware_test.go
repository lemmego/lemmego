package apikey_test

import (
	"context"
	"testing"
	"time"

	"lemmego.org/apikey"
	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/config"
)

// A request is let in only with a valid, unrevoked key of its scope, and a
// write needs a key that may write.
func TestMiddleware(t *testing.T) {
	store := apikey.NewMemoryStore()
	newKey := func(scope string, abilities ...string) (string, apikey.Key) {
		plaintext, key, err := apikey.New("fsk", scope, "test", abilities)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Create(context.Background(), &key); err != nil {
			t.Fatal(err)
		}
		return plaintext, key
	}
	reader, readerKey := newKey("acme", "read")
	writer, _ := newKey("acme", "read", "write")
	foreign, _ := newKey("globex", "read", "write")
	revoked, revokedKey := newKey("acme", "read")
	_ = store.Revoke(context.Background(), "acme", revokedKey.ID, time.Now())

	keys := apikey.Middleware(apikey.MiddlewareOptions{
		StoreFor: func(app.App) (apikey.Store, error) { return store, nil },
		Scope:    func(app.Context) (string, bool) { return "acme", true },
	})
	a := apptest.New(t,
		apptest.WithConfig(config.M{"app": config.M{"name": "test"}}),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/api/things", keys, func(c app.Context) error {
				key, _ := apikey.FromContext(c)
				return c.JSON(app.M{"key": key.Lookup})
			})
			a.Router().Post("/api/things", keys, apikey.Require("write"), func(c app.Context) error {
				return c.JSON(app.M{"ok": true})
			})
		}),
	)

	for name, c := range map[string]struct {
		method, header string
		want           int
	}{
		"no key":              {"GET", "", 401},
		"not a bearer":        {"GET", "Basic " + reader, 401},
		"a malformed key":     {"GET", "Bearer nonsense", 401},
		"a revoked key":       {"GET", "Bearer " + revoked, 401},
		"another scope's key": {"GET", "Bearer " + foreign, 401},
		"a read key reading":  {"GET", "Bearer " + reader, 200},
		"a read key writing":  {"POST", "Bearer " + reader, 403},
		"a write key writing": {"POST", "bearer " + writer, 200},
	} {
		request := a.Get("/api/things")
		if c.method == "POST" {
			request = a.Post("/api/things")
		}
		if c.header != "" {
			request = request.Header("Authorization", c.header)
		}
		if status := request.Send().StatusCode; status != c.want {
			t.Errorf("%s: status %d, want %d", name, status, c.want)
		}
	}
	if found, _ := store.Find(context.Background(), readerKey.Lookup); found.LastUsedAt == nil {
		t.Error("a used key has no last use")
	}
}
