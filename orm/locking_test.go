package orm

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestLockingClauseFollowsLimitAndOffsetOnEachDialect(t *testing.T) {
	cases := []struct {
		name    string
		dialect Dialect
		build   func(*Query[User]) *Query[User]
		want    string
	}{
		{"postgres update", Postgres(), func(q *Query[User]) *Query[User] { return q.ForUpdate() },
			` LIMIT $2 OFFSET $3 FOR UPDATE`},
		{"postgres share skip locked", Postgres(), func(q *Query[User]) *Query[User] { return q.SkipLocked().ForShare() },
			` LIMIT $2 OFFSET $3 FOR SHARE SKIP LOCKED`},
		{"postgres update of nowait", Postgres(), func(q *Query[User]) *Query[User] { return q.ForUpdateOf("users").NoWait() },
			` LIMIT $2 OFFSET $3 FOR UPDATE OF "users" NOWAIT`},
		{"mysql update skip locked", MySQL(), func(q *Query[User]) *Query[User] { return q.ForUpdate().SkipLocked() },
			" LIMIT ? OFFSET ? FOR UPDATE SKIP LOCKED"},
		{"mysql share", MySQL(), func(q *Query[User]) *Query[User] { return q.ForShare() },
			" LIMIT ? OFFSET ? FOR SHARE"},
		{"mysql update of", MySQL(), func(q *Query[User]) *Query[User] { return q.ForUpdateOf("users") },
			" LIMIT ? OFFSET ? FOR UPDATE OF `users`"},
		{"mariadb share nowait", MariaDB(), func(q *Query[User]) *Query[User] { return q.ForShare().NoWait() },
			" LIMIT ? OFFSET ? LOCK IN SHARE MODE NOWAIT"},
		{"mariadb update skip locked", MariaDB(), func(q *Query[User]) *Query[User] { return q.ForUpdate().SkipLocked() },
			" LIMIT ? OFFSET ? FOR UPDATE SKIP LOCKED"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			base := testDB(c.dialect).Model[User]().Where(Eq("id", 1)).Limit(5).Offset(10)
			query, _, err := c.build(base).buildSelect("")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(query, c.want) {
				t.Fatalf("got  %s\nwant it to end %q", query, c.want)
			}
		})
	}
}

func TestLockingIsRefusedWhereItCannotBeExpressed(t *testing.T) {
	for _, c := range []struct {
		name  string
		query *Query[User]
		want  error
	}{
		{"sqlite", testDB(SQLite()).Model[User]().ForUpdate(), ErrUnsupported},
		{"libsql", testDB(LibSQL()).Model[User]().ForShare(), ErrUnsupported},
		{"mariadb of", testDB(MariaDB()).Model[User]().ForUpdateOf("users"), ErrUnsupported},
		{"bad table", testDB(Postgres()).Model[User]().ForUpdateOf(`users"; DROP TABLE users; --`), ErrInvalidIdentifier},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, _, err := c.query.buildSelect(""); !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
		})
	}

	// A modifier with no lock to modify is a mistake, not a plain read.
	if _, _, err := testDB(Postgres()).Model[User]().SkipLocked().buildSelect(""); err == nil {
		t.Fatal("SkipLocked without ForUpdate or ForShare was accepted")
	}

	// PostgreSQL cannot lock the nullable side of an outer join.
	outer := testDB(Postgres()).Model[User]().LeftJoin[Post](RawPredicate(`"posts"."user_id" = "users"."id"`))
	if _, _, err := outer.ForUpdate().buildSelect(""); err == nil || !strings.Contains(err.Error(), "ForUpdateOf") {
		t.Fatalf("an outer join locked without OF: %v", err)
	}
	if query, _, err := outer.ForUpdateOf("users").buildSelect(""); err != nil || !strings.HasSuffix(query, `FOR UPDATE OF "users"`) {
		t.Fatalf("got %q, %v", query, err)
	}
}

// A locking read outside a transaction is released as the rows come back,
// before the caller can act on them, so every terminal refuses it — and does
// so before it reaches the database.
func TestLockingReadsRefuseToRunOutsideATransaction(t *testing.T) {
	db := testDB(Postgres())
	ctx := context.Background()
	locked := db.Model[User]().Where(Eq("id", 1)).ForUpdate()

	checks := map[string]func() error{
		"All":      func() error { _, err := locked.All(ctx); return err },
		"First":    func() error { _, err := locked.First(ctx); return err },
		"Find":     func() error { _, err := db.Model[User]().ForUpdate().Find(ctx, 1); return err },
		"Count":    func() error { _, err := locked.Count(ctx); return err },
		"Exists":   func() error { _, err := locked.Exists(ctx); return err },
		"Pluck":    func() error { _, err := locked.Pluck[int](ctx, "id"); return err },
		"Sum":      func() error { _, err := locked.Sum[int64](ctx, "id"); return err },
		"Min":      func() error { _, err := locked.Min[int64](ctx, "id"); return err },
		"Max":      func() error { _, err := locked.Max[int64](ctx, "id"); return err },
		"Paginate": func() error { _, err := locked.Paginate(ctx, 1, 10); return err },
	}
	for name, check := range checks {
		if err := check(); !errors.Is(err, ErrLockOutsideTransaction) {
			t.Errorf("%s: got %v, want ErrLockOutsideTransaction", name, err)
		}
	}
}

func TestLockingReadsRunInATransaction(t *testing.T) {
	db := openTestDB(t) // SQLite, which refuses the lock itself
	ctx := context.Background()
	err := db.Transaction(ctx, func(tx *Tx) error {
		_, err := tx.Model[User]().ForUpdate().All(ctx)
		return err
	})
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("got %v, want the dialect's refusal rather than the transaction check's", err)
	}
	if inTransaction(db.executor()) {
		t.Fatal("the connection was taken for a transaction")
	}
}

// An aggregate over a locking read locks in a derived table, because
// PostgreSQL refuses FOR UPDATE beside an aggregate function.
func TestLockedAggregatesLockADerivedTable(t *testing.T) {
	q := testDB(Postgres()).Model[User]().Where(Eq("id", 1)).ForUpdate()
	inner, _, err := q.unordered().buildSelect("1")
	if err != nil {
		t.Fatal(err)
	}
	got := derivedAggregate(q.state.dialect, "COUNT(*)", inner)
	want := `SELECT COUNT(*) FROM (SELECT 1 FROM "users" WHERE "id" = $1 FOR UPDATE) AS "orm_rows"`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestAsKeepsTheLock(t *testing.T) {
	type idOnly struct{ ID int }
	query, _, err := testDB(MySQL()).Model[User]().ForShare().SkipLocked().As[idOnly]().Select("id").buildSelect("")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(query, "FOR SHARE SKIP LOCKED") {
		t.Fatalf("As dropped the lock: %s", query)
	}
}
