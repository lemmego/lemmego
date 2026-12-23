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
			_, err := db.Model[LockJob]().Where(slow[b.name]).MaxExecutionTime(budget).All(ctx)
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
				_, err = tx.Model[LockJob]().Where(slow[b.name]).MaxExecutionTime(budget).All(ctx)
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
