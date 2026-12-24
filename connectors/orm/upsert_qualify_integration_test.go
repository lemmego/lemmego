package ormconnector

import (
	"context"
	"fmt"
	"os"
	"testing"

	"lemmego.org/db/dbconfig"
	"lemmego.org/orm"
)

// IntegrationHealth counts a connection's failures in a row: the upsert a
// failed check runs adds one to the stored count.
type IntegrationHealth struct {
	ID                  int `orm:"primaryKey;autoIncrement"`
	Name                string
	ConsecutiveFailures int
	LastError           string
}

func (IntegrationHealth) TableName() string { return "orm_integration_health" }

var integrationHealthDDL = map[string]string{
	"postgres": `CREATE TABLE %s (id SERIAL PRIMARY KEY, name TEXT NOT NULL UNIQUE, consecutive_failures INTEGER NOT NULL, last_error TEXT NOT NULL)`,
	"mysql":    `CREATE TABLE %s (id INT AUTO_INCREMENT PRIMARY KEY, name VARCHAR(32) NOT NULL UNIQUE, consecutive_failures INT NOT NULL, last_error VARCHAR(64) NOT NULL) ENGINE=InnoDB`,
}

// consecutive_failures = consecutive_failures + 1 adds one to the stored
// count on each server. PostgreSQL, and MySQL beside the row alias
// orm.Inserted names, refused the bare column as ambiguous between the
// stored and the proposed row; orm.Inserted still reads the proposed one.
func TestIntegrationUpsertBareColumnReadsTheStoredRow(t *testing.T) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			dsn := os.Getenv(b.envVar)
			if dsn == "" {
				t.Skipf("set %s to run the %s integration tests", b.envVar, b.name)
			}
			db, err := Connect(dbconfig.Connection{Driver: b.name, URL: dsn, MaxOpenConns: 2})
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			tables := []string{"orm_integration_health", "orm_integration_health_b"}
			drop := func() {
				for _, table := range tables {
					_, _ = db.Exec(context.Background(), "DROP TABLE IF EXISTS "+table)
				}
			}
			t.Cleanup(func() { drop(); db.Close() })
			drop()
			for _, table := range tables {
				if _, err := db.Exec(ctx, fmt.Sprintf(integrationHealthDDL[b.family()], table)); err != nil {
					t.Fatal(err)
				}
			}

			conflict := []string{"name"}
			state := func(t *testing.T, q *orm.Query[IntegrationHealth], name string) string {
				t.Helper()
				row, err := q.Where(orm.Eq("name", name)).First(ctx)
				if err != nil {
					t.Fatal(err)
				}
				return fmt.Sprintf("%d:%s", row.ConsecutiveFailures, row.LastError)
			}
			upsert := func(t *testing.T, q *orm.Query[IntegrationHealth], message string, assignments map[string]orm.SQLExpr) {
				t.Helper()
				if _, err := q.UpsertExpr(ctx, &IntegrationHealth{Name: "stripe", LastError: message}, conflict, assignments); err != nil {
					t.Fatalf("UpsertExpr %v: %v", assignments, err)
				}
			}
			q := db.Model[IntegrationHealth]()
			increment := map[string]orm.SQLExpr{"consecutive_failures": orm.Expr("consecutive_failures + 1")}

			upsert(t, q, "first", increment) // inserted, 0
			upsert(t, q, "second", increment)
			upsert(t, q, "third", increment)
			if got := state(t, q, "stripe"); got != "2:first" {
				t.Fatalf("after two increments = %s, want 2:first", got)
			}

			// orm.Inserted alone, and beside a bare column: the row alias is
			// written on MySQL, and the bare column still reads the stored row.
			upsert(t, q, "fourth", map[string]orm.SQLExpr{"last_error": orm.Inserted("last_error")})
			if got := state(t, q, "stripe"); got != "2:fourth" {
				t.Fatalf("after Inserted = %s, want 2:fourth", got)
			}
			upsert(t, q, "fifth", map[string]orm.SQLExpr{
				"consecutive_failures": orm.Expr("consecutive_failures + ?", 10),
				"last_error":           orm.Inserted("last_error"),
			})
			if got := state(t, q, "stripe"); got != "12:fifth" {
				t.Fatalf("after the mixed upsert = %s, want 12:fifth", got)
			}

			// UpsertBatch, which always writes MySQL's row alias: one stored
			// row and one new.
			if _, err := q.UpsertBatch(ctx, []*IntegrationHealth{{Name: "stripe", LastError: "sixth"}, {Name: "slack", LastError: "new"}}, conflict,
				map[string]orm.SQLExpr{
					"consecutive_failures": orm.Expr("consecutive_failures + 1"),
					"last_error":           orm.Inserted("last_error"),
				}); err != nil {
				t.Fatalf("UpsertBatch: %v", err)
			}
			if got := state(t, q, "stripe") + "," + state(t, q, "slack"); got != "13:sixth,0:new" {
				t.Fatalf("after UpsertBatch = %s, want 13:sixth,0:new", got)
			}

			// The table qualified is the one Table names.
			other := db.Model[IntegrationHealth]().Table("orm_integration_health_b")
			upsert(t, other, "b1", increment)
			upsert(t, other, "b2", map[string]orm.SQLExpr{
				"consecutive_failures": orm.Expr("consecutive_failures + 5"),
				"last_error":           orm.Inserted("last_error"),
			})
			if got := state(t, other, "stripe"); got != "5:b2" {
				t.Fatalf("through Table = %s, want 5:b2", got)
			}

			if b.name == "postgres" {
				// The conflict update's WHERE reads the stored row too.
				for _, message := range []string{"w1", "w2"} {
					if _, err := q.UpsertExprWhere(ctx, &IntegrationHealth{Name: "stripe", LastError: message}, conflict,
						map[string]orm.SQLExpr{"consecutive_failures": orm.Expr("consecutive_failures + 1"), "last_error": orm.Inserted("last_error")},
						orm.Lt("consecutive_failures", 14)); err != nil {
						t.Fatalf("UpsertExprWhere: %v", err)
					}
				}
				if got := state(t, q, "stripe"); got != "14:w1" {
					t.Fatalf("after UpsertExprWhere = %s, want 14:w1", got)
				}
			}
		})
	}
}
