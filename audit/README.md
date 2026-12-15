# audit

An audit log: who did what to which record, and when.

```go
store, _ := sqlstore.New(conn) // create the table from sqlstore.SchemaStatements in a migration

_ = store.Append(ctx, &audit.Entry{
    Scope:   tenantID,
    Actor:   audit.Actor{Kind: "user", ID: user.ID, Name: user.Name},
    Action:  "board.updated",
    Subject: audit.Subject{Type: "board", ID: board.ID, Label: board.Name},
    Changes: audit.Diff(before, after), // only the fields that changed
    IP:      clientIP, UserAgent: r.UserAgent(),
})

page, _ := store.List(ctx, audit.Query{Scope: tenantID, ActionPrefix: "board", Limit: 50})
next, _ := store.List(ctx, audit.Query{Scope: tenantID, Before: page[len(page)-1].ID})
```

Entries are written once and never changed. `List` returns them newest
first, paged by id, filtered by actor, action (exactly or by a dotted
prefix: `board` matches `board.updated`, not `boards.imported`) or
subject. `Prune` removes entries older than a time, for a retention
policy.

The actor's name and the subject's label are stored as they were, so the
log still reads after a user or record is deleted. `NewMemoryStore` is
for tests.

## Recording every change

`Middleware` records each successful POST, PUT, PATCH or DELETE after its
handler, named after the matched route (`DELETE /admin/boards/{board}` is
`boards.delete`), about the record its last param names, with the JSON or
form fields it was sent and secrets redacted:

```go
trail := audit.Middleware(audit.MiddlewareOptions{
    StoreFor: func(a app.App) (audit.Store, error) { conn, _ := db.Resolve(a); return sqlstore.New(conn) },
    Scope:    func(c app.Context) (string, bool) { t, ok := provider.Selected(c.RequestContext()); return t.ID, ok },
    Actor:    func(c app.Context) audit.Actor { /* the signed-in user */ },
    Paths:    []string{"/admin/"},
    Skip:     regexp.MustCompile(`mark-read|typing`),
})
```

A refused or failed request, a read and a skipped route leave nothing. A
new route is recorded without anyone remembering to.

## Retention

`PruneJob` removes entries older than its `Retention`; register it with the
queue and schedule it daily.
