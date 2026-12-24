package ormconnector

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"lemmego.org/db/dbconfig"
	"lemmego.org/orm"
)

// ErrorGroup is one error fingerprint's occurrences: a count that adds up,
// the earliest and latest sighting, and the latest message unless a report
// carries none.
type ErrorGroup struct {
	Fingerprint string `orm:"primaryKey"`
	Count       int
	FirstSeen   int64
	LastSeen    int64
	Message     *string
	Score       int
}

func (ErrorGroup) TableName() string { return "orm_error_groups" }

func errorText(s string) *string { return &s }

// orm.Inserted inside orm.Expr on each server — EXCLUDED on PostgreSQL, the
// row alias on MySQL, VALUES() on MariaDB — beside bare columns that read
// the stored row and ordinary arguments bound around it: two upserts leave
// the count summed, the earliest first_seen and latest last_seen, the
// message replaced unless the report has none, and the score weighted, in
// UpsertBatch and UpsertExpr alike.
func TestIntegrationUpsertInsertedInsideExpr(t *testing.T) {
	ddl := map[string]string{
		"postgres": `CREATE TABLE orm_error_groups (fingerprint TEXT PRIMARY KEY, count INTEGER NOT NULL, first_seen BIGINT NOT NULL, last_seen BIGINT NOT NULL, message TEXT, score INTEGER NOT NULL)`,
		"mysql":    `CREATE TABLE orm_error_groups (fingerprint VARCHAR(64) PRIMARY KEY, count INT NOT NULL, first_seen BIGINT NOT NULL, last_seen BIGINT NOT NULL, message VARCHAR(255), score INT NOT NULL) ENGINE=InnoDB`,
	}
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
			t.Cleanup(func() {
				_, _ = db.Exec(context.Background(), "DROP TABLE IF EXISTS orm_error_groups")
				db.Close()
			})
			for _, statement := range []string{"DROP TABLE IF EXISTS orm_error_groups", ddl[b.family()]} {
				if _, err := db.Exec(ctx, statement); err != nil {
					t.Fatal(err)
				}
			}
			groups := func() map[string]string {
				t.Helper()
				rows, err := db.Model[ErrorGroup]().All(ctx)
				if err != nil {
					t.Fatal(err)
				}
				out := map[string]string{}
				for _, row := range rows {
					message := "<nil>"
					if row.Message != nil {
						message = *row.Message
					}
					out[row.Fingerprint] = fmt.Sprintf("%d %d %d %s %d", row.Count, row.FirstSeen, row.LastSeen, message, row.Score)
				}
				return out
			}

			q := db.Model[ErrorGroup]()
			conflict := []string{"fingerprint"}
			assignments := map[string]orm.SQLExpr{
				"count":      orm.Expr("count + ?", orm.Inserted("count")),
				"first_seen": orm.Expr("LEAST(first_seen, ?)", orm.Inserted("first_seen")),
				"last_seen":  orm.Expr("GREATEST(last_seen, ?)", orm.Inserted("last_seen")),
				"message":    orm.Expr("COALESCE(?, message)", orm.Inserted("message")),
				"score":      orm.Expr("score * ? + ? * ?", 2, orm.Inserted("score"), 3),
			}
			if _, err := q.UpsertBatch(ctx, []*ErrorGroup{
				{"a", 1, 100, 100, errorText("first a"), 1},
				{"b", 2, 200, 200, errorText("first b"), 1},
			}, conflict, assignments); err != nil {
				t.Fatal(err)
			}
			if _, err := q.UpsertBatch(ctx, []*ErrorGroup{
				{"a", 3, 50, 150, nil, 1},
				{"b", 1, 250, 180, errorText("b2"), 2},
				{"c", 1, 300, 300, nil, 4},
			}, conflict, assignments); err != nil {
				t.Fatal(err)
			}
			if _, err := q.UpsertExpr(ctx, &ErrorGroup{"c", 5, 290, 310, errorText("c2"), 0}, conflict, assignments); err != nil {
				t.Fatal(err)
			}
			if _, err := q.UpsertExpr(ctx, &ErrorGroup{"a", 2, 120, 140, errorText("a2"), 0}, conflict, assignments); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{
				"a": "6 50 150 a2 10",
				"b": "3 200 200 b2 8",
				"c": "6 290 310 c2 8",
			}
			if got := groups(); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("after two batches and two single upserts:\ngot  %v\nwant %v", got, want)
			}

			// Reading the stored row beside Inserted refuses a batch
			// repeating a key, as Added does.
			repeated := []*ErrorGroup{{"a", 1, 1, 1, nil, 0}, {"a", 1, 1, 1, nil, 0}}
			if _, err := q.UpsertBatch(ctx, repeated, conflict, assignments); !errors.Is(err, orm.ErrDuplicateConflictKeys) {
				t.Fatalf("a batch repeating a key answered %v, want ErrDuplicateConflictKeys", err)
			}

			// Added as an argument, in parentheses: a counter capped at 10.
			capped := map[string]orm.SQLExpr{"count": orm.Expr("LEAST(?, ?)", orm.Added("count"), 10)}
			for range 2 {
				if _, err := q.UpsertExpr(ctx, &ErrorGroup{Fingerprint: "b", Count: 4}, conflict, capped); err != nil {
					t.Fatal(err)
				}
			}
			if got := groups()["b"]; got != "10 200 200 b2 8" {
				t.Fatalf("3 + 4 + 4 capped at 10: %s", got)
			}
		})
	}
}
