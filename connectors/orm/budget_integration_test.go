package ormconnector

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"lemmego.org/db/dbconfig"
	"lemmego.org/orm"
)

// A statement over its MaxExecutionTime is stopped by the server: MySQL's
// MAX_EXECUTION_TIME hint, PostgreSQL's statement_timeout inside a
// transaction and its cancel request outside one.
func TestIntegrationMaxExecutionTime(t *testing.T) {
	slow := map[string]orm.Predicate{
		"mysql":    orm.RawPredicate("(SELECT COUNT(*) FROM information_schema.columns a, information_schema.columns b, information_schema.columns c) > 0"),
		"postgres": orm.RawPredicate("pg_sleep(3) IS NOT NULL"),
	}
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			// A backstop, so a budget that stopped working fails the
			// elapsed-time check below instead of running for an hour.
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			db := openLockBackend(t, b)
			budget := 200 * time.Millisecond

			started := time.Now()
			_, err := db.Model[LockJob]().Where(slow[b.family()]).MaxExecutionTime(budget).All(ctx)
			if !errors.Is(err, orm.ErrStatementTimeout) {
				t.Fatalf("got %v, want ErrStatementTimeout", err)
			}
			if took := time.Since(started); took > 2*time.Second {
				t.Fatalf("a %s budget took %s", budget, took)
			}

			if b.name != "postgres" {
				return
			}
			// Inside a transaction: the statement's own timeout, set for it
			// and put back after it.
			err = db.Transaction(ctx, func(tx *orm.Tx) error {
				if n, err := tx.Model[LockJob]().MaxExecutionTime(budget).Count(ctx); err != nil || n != 3 {
					t.Fatalf("count = %d, %v", n, err)
				}
				setting, err := tx.Raw[string]("SELECT current_setting('statement_timeout')").First(ctx)
				if err != nil || *setting != "0" {
					t.Fatalf("statement_timeout after the statement = %v, %v; want it put back to 0", setting, err)
				}
				_, err = tx.Model[LockJob]().Where(slow[b.family()]).MaxExecutionTime(budget).All(ctx)
				if !errors.Is(err, orm.ErrStatementTimeout) {
					t.Fatalf("in a transaction: got %v, want ErrStatementTimeout", err)
				}
				return err // the timeout aborted the transaction
			})
			if !errors.Is(err, orm.ErrStatementTimeout) {
				t.Fatal(err)
			}
		})
	}
}

// MariaDB's budget is SET STATEMENT max_statement_time=… FOR, which covers
// any statement — the writes MySQL's hint cannot — and is prepared with its
// placeholders like any other: a budgeted update applies, a slow one is
// stopped, and a budgeted locking read with an argument still locks.
func TestIntegrationMaxExecutionTimeOnMariaDBCoversWritesAndLocks(t *testing.T) {
	for _, b := range backends {
		if b.name != "mariadb" {
			continue
		}
		t.Run(b.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			db := openLockBackend(t, b)
			budget := 200 * time.Millisecond

			before, err := db.Model[LockJob]().Find(ctx, 1)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Model[LockJob]().Where(orm.Eq("id", 1)).MaxExecutionTime(time.Second).UpdateAll(ctx, map[string]any{"n": orm.Expr("n + 10")}); err != nil {
				t.Fatalf("a budgeted UpdateAll: %v", err)
			}
			if job, err := db.Model[LockJob]().Find(ctx, 1); err != nil || job.N != before.N+10 {
				t.Fatalf("after the budgeted update: %+v, %v", job, err)
			}

			slow := orm.RawPredicate("(SELECT COUNT(*) FROM information_schema.columns a, information_schema.columns b, information_schema.columns c) > ?", 0)
			started := time.Now()
			if _, err := db.Model[LockJob]().Where(slow).MaxExecutionTime(budget).UpdateAll(ctx, map[string]any{"n": 0}); !errors.Is(err, orm.ErrStatementTimeout) {
				t.Fatalf("a slow UpdateAll: got %v, want ErrStatementTimeout", err)
			}
			if took := time.Since(started); took > 2*time.Second {
				t.Fatalf("a %s budget on an update took %s", budget, took)
			}

			holder := begin(t, db)
			held, err := holder.Model[LockJob]().Where(orm.Eq("id", 2)).ForShare().MaxExecutionTime(time.Second).All(ctx)
			if err != nil || len(held) != 1 {
				t.Fatalf("a budgeted shared lock: %v, %d rows", err, len(held))
			}
			if _, err := begin(t, db).Model[LockJob]().Where(orm.Eq("id", 2)).ForUpdate().NoWait().First(ctx); err == nil {
				t.Fatal("the budgeted LOCK IN SHARE MODE read did not hold its row")
			}
		})
	}
}

// Every budgeted read reports a statement stopped for its budget as
// ErrStatementTimeout, however the server delivers the stop: MariaDB sends
// 1969 after the result has begun, so database/sql reports it from rows.Err
// rather than from the query, and a streamed result stopped part-way — MySQL's
// 3024, PostgreSQL's 57014 inside a transaction — arrives the same way.
func TestIntegrationMaxExecutionTimeOnEveryRead(t *testing.T) {
	slow := map[string]string{
		"mysql":    "(SELECT COUNT(*) FROM information_schema.columns a, information_schema.columns b, information_schema.columns c) > 0",
		"postgres": "pg_sleep(3) IS NOT NULL",
	}
	// A result the server has begun and would take minutes to finish, so the
	// stop arrives after its columns and some rows, from rows.Err.
	//
	// On MySQL and MariaDB each row pays a 10ms sleep, so the server produces
	// a few rows before the budget stops it and the client has almost nothing
	// to read past them. A result the server produced as fast as it could —
	// a cross join of help_topic three times over — had the server fill the
	// socket with rows until the stop, and a race-instrumented client on a
	// shared CI runner took four to five seconds to read through them to the
	// error: the test measured the client's reading speed, not the budget.
	streamed := map[string]string{
		"mysql":    "SELECT a.help_topic_id FROM mysql.help_topic a, mysql.help_topic b WHERE SLEEP(0.01) = 0",
		"postgres": "SELECT generate_series(1, 2000000000)",
	}
	const budget = 200 * time.Millisecond
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			db := openLockBackend(t, b)
			jobs := func() *orm.Query[LockJob] {
				return db.Model[LockJob]().Where(orm.RawPredicate(slow[b.family()])).MaxExecutionTime(budget)
			}
			raw := "SELECT id FROM orm_lock_jobs WHERE " + slow[b.family()]
			reads := []struct {
				name string
				run  func(context.Context) error
			}{
				{"All", func(ctx context.Context) error { _, err := jobs().All(ctx); return err }},
				{"First", func(ctx context.Context) error { _, err := jobs().First(ctx); return err }},
				{"Pluck", func(ctx context.Context) error { _, err := jobs().Pluck[int64](ctx, "n"); return err }},
				{"Count", func(ctx context.Context) error { _, err := jobs().Count(ctx); return err }},
				{"Sum", func(ctx context.Context) error { _, err := jobs().Sum[int64](ctx, "n"); return err }},
				{"Max", func(ctx context.Context) error { _, err := jobs().Max[int64](ctx, "n"); return err }},
				{"Exists", func(ctx context.Context) error { _, err := jobs().Exists(ctx); return err }},
				{"Paginate", func(ctx context.Context) error { _, err := jobs().Paginate(ctx, 1, 2); return err }},
				{"Raw.All", func(ctx context.Context) error {
					_, err := db.Raw[int64](raw).MaxExecutionTime(budget).All(ctx)
					return err
				}},
				{"Raw.First", func(ctx context.Context) error {
					_, err := db.Raw[int64](raw).MaxExecutionTime(budget).First(ctx)
					return err
				}},
				{"Raw.All streamed", func(ctx context.Context) error {
					_, err := db.Raw[int64](streamed[b.family()]).MaxExecutionTime(budget).All(ctx)
					return err
				}},
				{"Raw.All streamed in a transaction", func(ctx context.Context) error {
					return db.Transaction(ctx, func(tx *orm.Tx) error {
						_, err := tx.Raw[int64](streamed[b.family()]).MaxExecutionTime(budget).All(ctx)
						return err
					})
				}},
			}
			for _, read := range reads {
				t.Run(read.name, func(t *testing.T) {
					// A backstop, so a budget that stopped working fails the
					// elapsed-time check instead of running for an hour.
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					started := time.Now()
					err := read.run(ctx)
					if !errors.Is(err, orm.ErrStatementTimeout) {
						t.Fatalf("got %v, want ErrStatementTimeout", err)
					}
					if took := time.Since(started); took > 3*time.Second {
						t.Fatalf("a %s budget took %s", budget, took)
					}
				})
			}
		})
	}
}

// Inside a PostgreSQL transaction the budget bounds the caller's time, not
// only the server's. statement_timeout stops the server; a result it was
// streaming has by then sent rows the client would read and scan to the end
// before it saw the error — seconds, for a race-instrumented client — so a
// deadline past the budget ends the read too. On a pool of one connection:
//
//   - the streamed read returns ErrStatementTimeout well inside a second, the
//     Transaction returns that error rather than a rollback's, and the pool's
//     next query succeeds on a connection of its own;
//   - a statement the server stops by itself (pg_sleep) is stopped there,
//     inside the grace, so the transaction is rolled back and the connection
//     kept: the next query runs on the same backend.
func TestIntegrationMaxExecutionTimeInAPostgresTransactionBoundsTheCaller(t *testing.T) {
	dsn := os.Getenv("ORM_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set ORM_POSTGRES_DSN to run the postgres integration tests")
	}
	db, err := Connect(dbconfig.Connection{Driver: "postgres", URL: dsn, MaxOpenConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	const budget = 200 * time.Millisecond
	backend := func() int64 {
		t.Helper()
		pid, err := db.Raw[int64]("SELECT pg_backend_pid()").First(ctx)
		if err != nil {
			t.Fatalf("a query on the pool after the budgeted transaction: %v", err)
		}
		return *pid
	}

	started := time.Now()
	err = db.Transaction(ctx, func(tx *orm.Tx) error {
		_, err := tx.Raw[int64]("SELECT generate_series(1, 2000000000)").MaxExecutionTime(budget).All(ctx)
		return err
	})
	took := time.Since(started)
	if !errors.Is(err, orm.ErrStatementTimeout) {
		t.Fatalf("the streamed read in a transaction: got %v, want ErrStatementTimeout", err)
	}
	if took > time.Second {
		t.Fatalf("a %s budget on a streamed read in a transaction took %s", budget, took)
	}
	t.Logf("a %s budget on a streamed read in a transaction took %s", budget, took)
	before := backend()

	started = time.Now()
	err = db.Transaction(ctx, func(tx *orm.Tx) error {
		_, err := tx.Raw[int64]("SELECT 1 FROM pg_sleep(3)").MaxExecutionTime(budget).All(ctx)
		if !errors.Is(err, orm.ErrStatementTimeout) {
			t.Errorf("pg_sleep in a transaction: got %v, want ErrStatementTimeout", err)
		}
		if _, next := tx.Raw[int64]("SELECT 1").First(ctx); next == nil {
			t.Error("the transaction ran a statement after its budgeted one was stopped; want it aborted")
		}
		return err
	})
	if !errors.Is(err, orm.ErrStatementTimeout) {
		t.Fatalf("the Transaction returned %v, want the budget's ErrStatementTimeout", err)
	}
	if took := time.Since(started); took > time.Second {
		t.Fatalf("a %s budget on pg_sleep in a transaction took %s", budget, took)
	}
	if after := backend(); after != before {
		t.Fatalf("the server's own stop cost the connection: backend %d before, %d after", before, after)
	}
	setting, err := db.Raw[string]("SELECT current_setting('statement_timeout')").First(ctx)
	if err != nil || *setting != "0" {
		t.Fatalf("statement_timeout on the pooled connection = %v, %v; want 0", setting, err)
	}
}
