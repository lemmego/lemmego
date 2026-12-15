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
