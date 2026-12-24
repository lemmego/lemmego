package ormconnector

import (
	"context"
	"errors"
	"testing"
	"time"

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
