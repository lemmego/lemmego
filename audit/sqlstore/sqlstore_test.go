package sqlstore_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"

	"lemmego.org/audit"
	"lemmego.org/audit/sqlstore"
	"lemmego.org/db"
)

func stores(t *testing.T) map[string]audit.Store {
	t.Helper()
	pool, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "audit.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	for _, statement := range sqlstore.SchemaStatements(db.SQLite, "") {
		if _, err := pool.Exec(statement); err != nil {
			t.Fatalf("schema: %v\n%s", err, statement)
		}
	}
	sqlStore, err := sqlstore.NewWithPool(pool, db.SQLite)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]audit.Store{"memory": audit.NewMemoryStore(), "sqlite": sqlStore}
}

// Every store keeps the same promises: entries back newest first, scoped,
// filtered and paged, with what they changed, and pruned by age.
func TestTheStoreContract(t *testing.T) {
	for name, store := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			old := time.Date(2026, 1, 2, 3, 4, 5, 678901000, time.UTC)
			append := func(entry audit.Entry) audit.Entry {
				t.Helper()
				if err := store.Append(ctx, &entry); err != nil {
					t.Fatal(err)
				}
				return entry
			}
			grace := audit.Actor{Kind: "user", ID: "u1", Name: "Grace"}
			first := append(audit.Entry{Scope: "acme", Actor: grace, Action: "feedback.deleted", At: old,
				Subject: audit.Subject{Type: "feedback", ID: "f1", Label: "Dark mode"},
				Changes: map[string]audit.Change{"status": {From: "open", To: nil}}, Metadata: map[string]any{"reason": "spam"},
				IP: "203.0.113.7", UserAgent: "Mozilla"})
			append(audit.Entry{Scope: "acme", Actor: audit.Actor{Kind: "user", ID: "u2"}, Action: "settings.updated"})
			append(audit.Entry{Scope: "acme", Actor: grace, Action: "feedbacks.imported"})
			append(audit.Entry{Scope: "globex", Actor: grace, Action: "feedback.deleted"})
			last := append(audit.Entry{Scope: "acme", Actor: grace, Action: "feedback"})

			all, err := store.List(ctx, audit.Query{Scope: "acme"})
			if err != nil {
				t.Fatal(err)
			}
			if len(all) != 4 || all[0].ID != last.ID || all[3].ID != first.ID {
				t.Fatalf("acme's log = %+v; want its four entries, newest first", all)
			}
			got := all[3]
			if got.Subject.Label != "Dark mode" || got.Changes["status"].From != "open" || got.Metadata["reason"] != "spam" ||
				got.IP != "203.0.113.7" || got.UserAgent != "Mozilla" || !got.At.Equal(old) {
				t.Errorf("the first entry came back as %+v", got)
			}

			count := func(query audit.Query) int {
				t.Helper()
				query.Scope = "acme"
				entries, err := store.List(ctx, query)
				if err != nil {
					t.Fatal(err)
				}
				return len(entries)
			}
			// A dotted prefix: "feedback" is feedback and feedback.*, not
			// feedbacks.*; a wildcard in the prefix is literal.
			for prefix, want := range map[string]int{"feedback": 2, "feedback.deleted": 1, "settings": 1, "fee_back": 0, "feedback%": 0} {
				if got := count(audit.Query{ActionPrefix: prefix}); got != want {
					t.Errorf("action prefix %q: %d entries, want %d", prefix, got, want)
				}
			}
			if got := count(audit.Query{ActorID: "u1"}); got != 3 {
				t.Errorf("by actor: %d, want 3", got)
			}
			if got := count(audit.Query{SubjectType: "feedback", SubjectID: "f1"}); got != 1 {
				t.Errorf("by subject: %d, want 1", got)
			}
			page, _ := store.List(ctx, audit.Query{Scope: "acme", Limit: 2})
			rest, _ := store.List(ctx, audit.Query{Scope: "acme", Limit: 2, Before: page[1].ID})
			if len(page) != 2 || len(rest) != 2 || rest[0].ID >= page[1].ID {
				t.Errorf("paging: %d then %d entries", len(page), len(rest))
			}

			removed, err := store.Prune(ctx, old.Add(time.Hour))
			if err != nil || removed != 1 {
				t.Errorf("prune removed %d (%v), want the one old entry", removed, err)
			}
			if err := store.Append(ctx, &audit.Entry{Scope: "acme"}); err != audit.ErrNoAction {
				t.Errorf("an entry with no action: %v, want ErrNoAction", err)
			}
		})
	}
}

func TestSchemaRefusesAnUnsafeTableName(t *testing.T) {
	if sqlstore.SchemaStatements(db.MySQL, "audit; DROP TABLE users") != nil {
		t.Error("a table name that is not a bare identifier was accepted")
	}
	for _, dialect := range []db.Dialect{db.MySQL, db.Postgres, db.SQLite} {
		if len(sqlstore.SchemaStatements(dialect, "")) != 5 {
			t.Errorf("%s: want the table and four indexes", dialect)
		}
	}
}
