package orm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// slowSQLite counts to fifty million in a recursive CTE.
const slowSQLite = `(SELECT COUNT(*) FROM (WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 50000000) SELECT x FROM c)) > 0`

func TestMaxExecutionTimeStopsASlowStatementOnSQLite(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 1, 0, 0)

	started := time.Now()
	_, err := db.Model[User]().Where(RawPredicate(slowSQLite)).MaxExecutionTime(50 * time.Millisecond).All(ctx)
	if !errors.Is(err, ErrStatementTimeout) {
		t.Fatalf("got %v, want ErrStatementTimeout", err)
	}
	if took := time.Since(started); took > 2*time.Second {
		t.Fatalf("the budget of 50ms took %s", took)
	}
	if _, err := db.Raw[int64]("SELECT COUNT(*) FROM users WHERE " + slowSQLite).MaxExecutionTime(50 * time.Millisecond).All(ctx); !errors.Is(err, ErrStatementTimeout) {
		t.Fatalf("raw: got %v, want ErrStatementTimeout", err)
	}
	// A fast statement is untouched by its budget.
	if n, err := db.Model[User]().MaxExecutionTime(time.Second).Count(ctx); err != nil || n != 1 {
		t.Fatalf("count = %d, %v", n, err)
	}
}

func TestMaxExecutionTimeSQLOnMySQLAndMariaDB(t *testing.T) {
	ctx := context.Background()
	b := budget{dialect: MySQL(), limit: 1500 * time.Millisecond}
	query, _, _, err := b.prepare(ctx, `SELECT "id" FROM "users"`, true)
	if err != nil || query != `SELECT /*+ MAX_EXECUTION_TIME(1500) */ "id" FROM "users"` {
		t.Fatalf("mysql select: %s %v", query, err)
	}
	if _, _, _, err := b.prepare(ctx, "UPDATE users SET x = 1", false); err == nil {
		t.Fatal("MySQL took a budget on an UPDATE, which its hint does not apply to")
	}
	if _, _, _, err := b.prepare(ctx, "DELETE FROM users", true); err == nil {
		t.Fatal("MySQL took a budget on a raw DELETE")
	}
	maria := budget{dialect: MariaDB(), limit: 1500 * time.Millisecond}
	query, _, _, err = maria.prepare(ctx, "UPDATE users SET x = 1", false)
	if err != nil || query != "SET STATEMENT max_statement_time=1.5 FOR UPDATE users SET x = 1" {
		t.Fatalf("mariadb: %s %v", query, err)
	}
	if _, err := testDB(MySQL()).Model[User]().Where(Eq("id", 1)).MaxExecutionTime(time.Second).DeleteAll(ctx); err == nil ||
		!strings.Contains(err.Error(), "MAX_EXECUTION_TIME") {
		t.Fatalf("a budgeted MySQL DeleteAll answered %v", err)
	}
}
