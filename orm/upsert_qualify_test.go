package orm

import (
	"context"
	"database/sql"
	"strconv"
	"testing"
)

// IntegrationHealth counts a connection's failures in a row: the upsert a
// failed check runs adds one to the stored count.
type IntegrationHealth struct {
	ID                  int `orm:"primaryKey;autoIncrement"`
	Name                string
	ConsecutiveFailures int
	LastError           string
}

func (IntegrationHealth) TableName() string { return "integration_health" }

// A bare column in an upsert's assignment names the stored row on every
// database. PostgreSQL, and MySQL beside its row alias, found it ambiguous
// between the stored and the proposed row, so the ORM names the table.
func TestUpsertQualifiesABareColumnWithTheStoredRow(t *testing.T) {
	for _, c := range []struct {
		dialect Dialect
		in      string
		want    string
	}{
		{Postgres(), `consecutive_failures + 1`, `"health"."consecutive_failures" + 1`},
		{Postgres(), `"consecutive_failures" + $3`, `"health"."consecutive_failures" + $3`},
		{Postgres(), `consecutive_failures + EXCLUDED.consecutive_failures`, `"health"."consecutive_failures" + EXCLUDED.consecutive_failures`},
		{Postgres(), `EXCLUDED."last_error"`, `EXCLUDED."last_error"`},
		{Postgres(), `health.consecutive_failures + 1`, `health.consecutive_failures + 1`},
		{Postgres(), `GREATEST(Consecutive_Failures, $3)`, `GREATEST("health"."consecutive_failures", $3)`},
		{Postgres(), `CASE WHEN consecutive_failures > 3 THEN 'last_error' ELSE last_error END`,
			`CASE WHEN "health"."consecutive_failures" > 3 THEN 'last_error' ELSE "health"."last_error" END`},
		{Postgres(), `name(1) || name || E'name\'s' || $$name$$`, `name(1) || "health"."name" || E'name\'s' || $$name$$`},
		{Postgres(), `consecutive_failures::text || CAST(id AS name)`, `"health"."consecutive_failures"::text || CAST("health"."id" AS name)`},
		{Postgres(), `(SELECT max(consecutive_failures) FROM other WHERE other.id = id) + id`,
			`(SELECT max(consecutive_failures) FROM other WHERE other.id = id) + "health"."id"`},
		{Postgres(), `COALESCE((consecutive_failures), 0) -- consecutive_failures`,
			`COALESCE(("health"."consecutive_failures"), 0) -- consecutive_failures`},
		{Postgres(), `EXTRACT(name FROM id) + now() AT TIME ZONE name`, `EXTRACT(name FROM "health"."id") + now() AT TIME ZONE "health"."name"`},
		{Postgres(), `NOT consecutive_failures IS NULL AND id IN (1, id)`, `NOT "health"."consecutive_failures" IS NULL AND "health"."id" IN (1, "health"."id")`},
		{MySQL(), "consecutive_failures + 1", "`health`.`consecutive_failures` + 1"},
		{MySQL(), "`consecutive_failures` + `orm_new`.`consecutive_failures`", "`health`.`consecutive_failures` + `orm_new`.`consecutive_failures`"},
		{MySQL(), `CONCAT(last_error, "last_error", 'it\'s')`, "CONCAT(`health`.`last_error`, \"last_error\", 'it\\'s')"},
		{MySQL(), "DATE_ADD(name, INTERVAL id DAY)", "DATE_ADD(`health`.`name`, INTERVAL `health`.`id` DAY)"},
		{MariaDB(), "VALUES(`last_error`) + consecutive_failures", "VALUES(`last_error`) + `health`.`consecutive_failures`"},
		{SQLite(), `consecutive_failures + 1`, `consecutive_failures + 1`},
	} {
		got := testDB(c.dialect).Model[IntegrationHealth]().Table("health").qualifyStored(c.in)
		if got != c.want {
			t.Errorf("%s %s:\ngot  %s\nwant %s", c.dialect.Name(), c.in, got, c.want)
		}
	}
}

func TestUpsertStatementsQualifyBareColumns(t *testing.T) {
	conn := &fakeConn{}
	db := openFakeDB(t, Postgres(), conn)
	ctx := context.Background()
	_, err := db.Model[IntegrationHealth]().UpsertExprWhere(ctx, &IntegrationHealth{Name: "stripe"}, []string{"name"},
		map[string]SQLExpr{
			"consecutive_failures": Expr("consecutive_failures + ?", 1),
			"last_error":           Inserted("last_error"),
		}, Lt("consecutive_failures", 100))
	if err != nil {
		t.Fatal(err)
	}
	want := `INSERT INTO "integration_health" ("name", "consecutive_failures", "last_error") VALUES ($1, $2, $3) ON CONFLICT ("name") DO UPDATE SET "consecutive_failures" = "integration_health"."consecutive_failures" + $4, "last_error" = EXCLUDED."last_error" WHERE "integration_health"."consecutive_failures" < $5`
	if conn.lastQuery != want {
		t.Fatalf("got  %s\nwant %s", conn.lastQuery, want)
	}

	next := 3
	clause, _, err := testDB(MySQL()).Model[IntegrationHealth]().Table("health").batchConflictClause([]string{"name"},
		map[string]SQLExpr{"consecutive_failures": Expr("consecutive_failures + 1"), "last_error": Inserted("last_error")}, &next)
	if wantClause := " AS `orm_new` ON DUPLICATE KEY UPDATE `consecutive_failures` = `health`.`consecutive_failures` + 1, `last_error` = `orm_new`.`last_error`"; err != nil || clause != wantClause {
		t.Fatalf("got  %q %v\nwant %q", clause, err, wantClause)
	}
}

// On SQLite a bare column already read the stored row; it still does.
func TestUpsertExprIncrementsTheStoredValueOnSQLite(t *testing.T) {
	sqlDB, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDB.Close() })
	if _, err := sqlDB.Exec(`CREATE TABLE integration_health (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, consecutive_failures INTEGER NOT NULL, last_error TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	db, ctx := Open(sqlDB, SQLite()), context.Background()
	q := db.Model[IntegrationHealth]()
	conflict := []string{"name"}
	fail := func(message string, assignments map[string]SQLExpr) {
		t.Helper()
		if _, err := q.UpsertExpr(ctx, &IntegrationHealth{Name: "stripe", ConsecutiveFailures: 0, LastError: message}, conflict, assignments); err != nil {
			t.Fatal(err)
		}
	}
	state := func() string {
		t.Helper()
		row, err := q.Where(Eq("name", "stripe")).First(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return strconv.Itoa(row.ConsecutiveFailures) + ":" + row.LastError
	}
	fail("first", map[string]SQLExpr{"consecutive_failures": Expr("consecutive_failures + 1")})
	fail("second", map[string]SQLExpr{"consecutive_failures": Expr("consecutive_failures + 1")})
	if got := state(); got != "1:first" {
		t.Fatalf("after two failures = %s, want 1:first", got)
	}
	fail("third", map[string]SQLExpr{"consecutive_failures": Expr("consecutive_failures + ?", 10), "last_error": Inserted("last_error")})
	if got := state(); got != "11:third" {
		t.Fatalf("after the mixed upsert = %s, want 11:third", got)
	}
}
