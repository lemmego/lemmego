package orm

import (
	"context"
	"database/sql"
	"testing"
)

// The stale-statement retry runs outside a transaction only: inside an
// ambient one, as inside an explicit one, the query runs on the transaction
// and an error is returned, Postgres having aborted the transaction already.
func TestAmbientTransactionDoesNotRetryStaleStatements(t *testing.T) {
	sqlDB, err := sql.Open("sqlite3_counting", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDB.Close() })
	db := Open(sqlDB, SQLite(), WithStatementCache(0))
	ctx := WithConnection(context.Background(), db)

	outside, err := resolve(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := outside.exec.(pool); !ok {
		t.Fatalf("outside a transaction the executor is %T, want the retrying pool", outside.exec)
	}
	err = Transaction(ctx, func(ctx context.Context) error {
		inside, err := resolve(ctx, false)
		if err != nil {
			return err
		}
		if _, ok := inside.exec.(pool); ok || !inTransaction(inside.exec) {
			t.Errorf("inside a transaction the executor is %T, want the transaction's", inside.exec)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
