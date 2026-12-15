# apikey

API keys your users create to call your API: shown once, stored only as a
hash, scoped (usually by tenant), limited to abilities such as `read` and
`write`, revocable, and remembering when they were last used.

```go
plaintext, key, _ := apikey.New("acme", tenantID, "Zapier", []string{"read"})
_ = store.Create(ctx, &key) // show plaintext to the user once; it is not stored

keys := apikey.Middleware(apikey.MiddlewareOptions{
    StoreFor: func(a app.App) (apikey.Store, error) { conn, _ := db.Resolve(a); return sqlstore.New(conn) },
    Scope:    func(c app.Context) (string, bool) { t, ok := provider.Selected(c.RequestContext()); return t.ID, ok },
})
r.Get("/api/v1/things", keys, listThings)
r.Post("/api/v1/things", keys, apikey.Require("write"), createThing)
```

A key reads `<prefix>_<lookup>_<secret>`. The lookup finds the row; the
whole key is compared with its SHA-256 hash in constant time. The prefix
tells a leaked key's origin at a glance, and lets secret scanners find it.

The middleware answers 401 for no key, a malformed, unknown or revoked
key, or one from another scope, and records a key's use at most once a
minute. `apikey.FromContext(c)` is the key in a handler. Create the table
from `sqlstore.SchemaStatements` in a migration; `NewMemoryStore` is for
tests.
