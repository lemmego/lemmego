package orm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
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

const errorGroupSchema = `CREATE TABLE error_groups (fingerprint TEXT PRIMARY KEY, count INTEGER NOT NULL, first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL, message TEXT, score INTEGER NOT NULL)`

// errorGroupAssignments combine each stored value with the proposed one.
// greatest and least are the database's two-argument maximum and minimum:
// GREATEST and LEAST, or SQLite's MAX and MIN.
func errorGroupAssignments(greatest, least string) map[string]SQLExpr {
	return map[string]SQLExpr{
		"count":      Expr("count + ?", Inserted("count")),
		"first_seen": Expr(least+"(first_seen, ?)", Inserted("first_seen")),
		"last_seen":  Expr(greatest+"(last_seen, ?)", Inserted("last_seen")),
		"message":    Expr("COALESCE(?, message)", Inserted("message")),
		// Ordinary arguments on either side of the proposed value.
		"score": Expr("score * ? + ? * ?", 2, Inserted("score"), 3),
	}
}

func text(s string) *string { return &s }

// orm.Inserted inside orm.Expr is written in place — EXCLUDED, the row
// alias, VALUES() — while the bare columns beside it name the stored row and
// the ordinary arguments are bound and numbered around it.
func TestInsertedInsideExprSQLOnEachDialect(t *testing.T) {
	for _, c := range []struct {
		dialect Dialect
		batch   string
		expr    string
	}{
		{Postgres(),
			`INSERT INTO "error_groups" ("fingerprint", "count", "first_seen", "last_seen", "message", "score") VALUES ($1, $2, $3, $4, $5, $6)` +
				` ON CONFLICT ("fingerprint") DO UPDATE SET "count" = "error_groups"."count" + EXCLUDED."count",` +
				` "first_seen" = LEAST("error_groups"."first_seen", EXCLUDED."first_seen"),` +
				` "last_seen" = GREATEST("error_groups"."last_seen", EXCLUDED."last_seen"),` +
				` "message" = COALESCE(EXCLUDED."message", "error_groups"."message"),` +
				` "score" = "error_groups"."score" * $7 + EXCLUDED."score" * $8`,
			`INSERT INTO "error_groups" ("fingerprint", "count", "first_seen", "last_seen", "message", "score") VALUES ($1, $2, $3, $4, $5, $6)` +
				` ON CONFLICT ("fingerprint") DO UPDATE SET "count" = "error_groups"."count" + EXCLUDED."count",` +
				` "first_seen" = LEAST("error_groups"."first_seen", EXCLUDED."first_seen"),` +
				` "last_seen" = GREATEST("error_groups"."last_seen", EXCLUDED."last_seen"),` +
				` "message" = COALESCE(EXCLUDED."message", "error_groups"."message"),` +
				` "score" = "error_groups"."score" * $7 + EXCLUDED."score" * $8`},
		{SQLite(),
			`INSERT INTO "error_groups" ("fingerprint", "count", "first_seen", "last_seen", "message", "score") VALUES (?, ?, ?, ?, ?, ?)` +
				` ON CONFLICT ("fingerprint") DO UPDATE SET "count" = count + EXCLUDED."count",` +
				` "first_seen" = LEAST(first_seen, EXCLUDED."first_seen"),` +
				` "last_seen" = GREATEST(last_seen, EXCLUDED."last_seen"),` +
				` "message" = COALESCE(EXCLUDED."message", message),` +
				` "score" = score * ? + EXCLUDED."score" * ?`,
			`INSERT INTO "error_groups" ("fingerprint", "count", "first_seen", "last_seen", "message", "score") VALUES (?, ?, ?, ?, ?, ?)` +
				` ON CONFLICT ("fingerprint") DO UPDATE SET "count" = count + EXCLUDED."count",` +
				` "first_seen" = LEAST(first_seen, EXCLUDED."first_seen"),` +
				` "last_seen" = GREATEST(last_seen, EXCLUDED."last_seen"),` +
				` "message" = COALESCE(EXCLUDED."message", message),` +
				` "score" = score * ? + EXCLUDED."score" * ?`},
		{MySQL(),
			"INSERT INTO `error_groups` (`fingerprint`, `count`, `first_seen`, `last_seen`, `message`, `score`) VALUES (?, ?, ?, ?, ?, ?)" +
				" AS `orm_new` ON DUPLICATE KEY UPDATE `count` = `error_groups`.`count` + `orm_new`.`count`," +
				" `first_seen` = LEAST(`error_groups`.`first_seen`, `orm_new`.`first_seen`)," +
				" `last_seen` = GREATEST(`error_groups`.`last_seen`, `orm_new`.`last_seen`)," +
				" `message` = COALESCE(`orm_new`.`message`, `error_groups`.`message`)," +
				" `score` = `error_groups`.`score` * ? + `orm_new`.`score` * ?",
			"INSERT INTO `error_groups` (`fingerprint`, `count`, `first_seen`, `last_seen`, `message`, `score`) VALUES (?, ?, ?, ?, ?, ?)" +
				" AS `orm_new` ON DUPLICATE KEY UPDATE `count` = `error_groups`.`count` + `orm_new`.`count`," +
				" `first_seen` = LEAST(`error_groups`.`first_seen`, `orm_new`.`first_seen`)," +
				" `last_seen` = GREATEST(`error_groups`.`last_seen`, `orm_new`.`last_seen`)," +
				" `message` = COALESCE(`orm_new`.`message`, `error_groups`.`message`)," +
				" `score` = `error_groups`.`score` * ? + `orm_new`.`score` * ?"},
		{MariaDB(),
			"INSERT INTO `error_groups` (`fingerprint`, `count`, `first_seen`, `last_seen`, `message`, `score`) VALUES (?, ?, ?, ?, ?, ?)" +
				" ON DUPLICATE KEY UPDATE `count` = `error_groups`.`count` + VALUES(`count`)," +
				" `first_seen` = LEAST(`error_groups`.`first_seen`, VALUES(`first_seen`))," +
				" `last_seen` = GREATEST(`error_groups`.`last_seen`, VALUES(`last_seen`))," +
				" `message` = COALESCE(VALUES(`message`), `error_groups`.`message`)," +
				" `score` = `error_groups`.`score` * ? + VALUES(`score`) * ?",
			"INSERT INTO `error_groups` (`fingerprint`, `count`, `first_seen`, `last_seen`, `message`, `score`) VALUES (?, ?, ?, ?, ?, ?)" +
				" ON DUPLICATE KEY UPDATE `count` = `error_groups`.`count` + VALUES(`count`)," +
				" `first_seen` = LEAST(`error_groups`.`first_seen`, VALUES(`first_seen`))," +
				" `last_seen` = GREATEST(`error_groups`.`last_seen`, VALUES(`last_seen`))," +
				" `message` = COALESCE(VALUES(`message`), `error_groups`.`message`)," +
				" `score` = `error_groups`.`score` * ? + VALUES(`score`) * ?"},
	} {
		row := &ErrorGroup{Fingerprint: "f", Count: 1, FirstSeen: 10, LastSeen: 10, Message: text("boom"), Score: 5}
		assignments := errorGroupAssignments("GREATEST", "LEAST")
		check := func(method, want string, conn *fakeConn) {
			t.Helper()
			if conn.lastQuery != want {
				t.Errorf("%s on %T:\ngot  %s\nwant %s", method, c.dialect, conn.lastQuery, want)
			}
			// The six inserted values, then 2 and 3: the proposed score
			// binds nothing.
			if len(conn.lastArgs) != 8 || conn.lastArgs[6].Value != int64(2) || conn.lastArgs[7].Value != int64(3) {
				t.Errorf("%s on %T bound %#v", method, c.dialect, conn.lastArgs)
			}
		}

		conn := &fakeConn{}
		if _, err := openFakeDB(t, c.dialect, conn).Model[ErrorGroup]().UpsertBatch(context.Background(),
			[]*ErrorGroup{row}, []string{"fingerprint"}, assignments); err != nil {
			t.Fatalf("UpsertBatch on %T: %v", c.dialect, err)
		}
		check("UpsertBatch", c.batch, conn)

		conn = &fakeConn{}
		if _, err := openFakeDB(t, c.dialect, conn).Model[ErrorGroup]().UpsertExpr(context.Background(),
			row, []string{"fingerprint"}, assignments); err != nil {
			t.Fatalf("UpsertExpr on %T: %v", c.dialect, err)
		}
		check("UpsertExpr", c.expr, conn)
	}
}

func errorGroups(t *testing.T, db *DB) map[string]ErrorGroup {
	t.Helper()
	rows, err := db.Model[ErrorGroup]().All(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]ErrorGroup, len(rows))
	for _, row := range rows {
		out[row.Fingerprint] = row
	}
	return out
}

func describeGroup(group ErrorGroup) string {
	message := "<nil>"
	if group.Message != nil {
		message = *group.Message
	}
	return fmt.Sprintf("%s %d %d %d %s %d", group.Fingerprint, group.Count, group.FirstSeen, group.LastSeen, message, group.Score)
}

// Two upserts leave each stored value combined with the proposed one: the
// count summed, the earliest first_seen and the latest last_seen kept, the
// message replaced unless the report has none, and the score doubled and
// the proposed one tripled — on SQLite, whose two-argument maximum and
// minimum are MAX and MIN.
func TestInsertedInsideExprCombinesWithTheStoredRow(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	if _, err := db.SQLDB().Exec(errorGroupSchema); err != nil {
		t.Fatal(err)
	}
	q := db.Model[ErrorGroup]()
	conflict := []string{"fingerprint"}
	assignments := errorGroupAssignments("MAX", "MIN")

	if _, err := q.UpsertBatch(ctx, []*ErrorGroup{
		{"a", 1, 100, 100, text("first a"), 1},
		{"b", 2, 200, 200, text("first b"), 1},
	}, conflict, assignments); err != nil {
		t.Fatal(err)
	}
	if _, err := q.UpsertBatch(ctx, []*ErrorGroup{
		{"a", 3, 50, 150, nil, 1},         // earlier and later: both move; no message keeps the stored one
		{"b", 1, 250, 180, text("b2"), 2}, // inside the range: neither moves
		{"c", 1, 300, 300, nil, 4},
	}, conflict, assignments); err != nil {
		t.Fatal(err)
	}
	if _, err := q.UpsertExpr(ctx, &ErrorGroup{"c", 5, 290, 310, text("c2"), 0}, conflict, assignments); err != nil {
		t.Fatal(err)
	}
	got := errorGroups(t, db)
	for _, want := range []string{
		"a 4 50 150 first a 5",
		"b 3 200 200 b2 8",
		"c 6 290 310 c2 8",
	} {
		if have := describeGroup(got[want[:1]]); have != want {
			t.Errorf("got  %s\nwant %s", have, want)
		}
	}
}

// An expression that reads the stored row beside orm.Inserted makes a batch
// repeating a key refused, as orm.Added does; one that reads only the
// proposed row lets it collapse. orm.Added is an argument too, written in
// parentheses.
func TestInsertedInsideExprAndTheDuplicateKeyRefusal(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	if _, err := db.SQLDB().Exec(errorGroupSchema); err != nil {
		t.Fatal(err)
	}
	q := db.Model[ErrorGroup]()
	conflict := []string{"fingerprint"}
	repeated := []*ErrorGroup{{"a", 1, 10, 10, nil, 1}, {"a", 2, 20, 20, nil, 1}}

	for name, assignments := range map[string]map[string]SQLExpr{
		"MAX over the stored column":   {"last_seen": Expr("MAX(last_seen, ?)", Inserted("last_seen"))},
		"COALESCE falling back to it":  {"message": Expr("COALESCE(?, message)", Inserted("message"))},
		"Added as an argument":         {"count": Expr("MIN(?, 100)", Added("count"))},
		"the table-qualified column":   {"count": Expr("error_groups.count + ?", Inserted("count"))},
		"one of several, with another": {"score": Inserted("score"), "count": Expr("count + ?", Inserted("count"))},
	} {
		if _, err := q.UpsertBatch(ctx, repeated, conflict, assignments); !errors.Is(err, ErrDuplicateConflictKeys) {
			t.Errorf("%s: a batch repeating a key answered %v, want ErrDuplicateConflictKeys", name, err)
		}
	}
	if got := errorGroups(t, db); len(got) != 0 {
		t.Fatalf("a refused batch wrote %v", got)
	}

	overwrite := map[string]SQLExpr{
		"count":   Expr("? * ?", Inserted("count"), 10),
		"message": Expr("COALESCE(?, ?)", Inserted("message"), "none"),
	}
	if _, err := q.UpsertBatch(ctx, repeated, conflict, overwrite); err != nil {
		t.Fatalf("a batch whose assignments read only the proposed row: %v", err)
	}
	if _, err := q.UpsertBatch(ctx, repeated[:1], conflict, overwrite); err != nil {
		t.Fatal(err)
	}
	if got := describeGroup(errorGroups(t, db)["a"]); got != "a 10 20 20 none 1" {
		t.Fatalf("the overwritten row: %s", got)
	}

	// Added inside an expression caps an accumulating counter.
	capped := map[string]SQLExpr{"count": Expr("MIN(?, ?)", Added("count"), 25)}
	for range 3 {
		if _, err := q.UpsertExpr(ctx, &ErrorGroup{"a", 7, 0, 0, nil, 0}, conflict, capped); err != nil {
			t.Fatal(err)
		}
	}
	if got := errorGroups(t, db)["a"].Count; got != 25 {
		t.Fatalf("10 + 7 + 7 + 7 capped at 25 left %d", got)
	}
}

// An argument that is an expression other than orm.Inserted or orm.Added
// would be bound as a value, which no driver takes, so it is refused; a bad
// column inside one is the identifier error it is on its own.
func TestExprRefusesAnExpressionArgumentOtherThanInserted(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	if _, err := db.SQLDB().Exec(errorGroupSchema); err != nil {
		t.Fatal(err)
	}
	q := db.Model[ErrorGroup]()
	row := []*ErrorGroup{{"a", 1, 10, 10, nil, 1}}
	conflict := []string{"fingerprint"}

	for name, value := range map[string]SQLExpr{
		"an Expr":          Expr("count + ?", Expr("1")),
		"an aliased one":   Expr("count + ?", Inserted("count").As("c")),
		"a Sub":            Expr("count + ?", Sub(q.Select("count"))),
		"a bad identifier": Expr("count + ?", Inserted("count; --")),
	} {
		_, batchErr := q.UpsertBatch(ctx, row, conflict, map[string]SQLExpr{"count": value})
		_, exprErr := q.UpsertExpr(ctx, row[0], conflict, map[string]SQLExpr{"count": value})
		for method, err := range map[string]error{"UpsertBatch": batchErr, "UpsertExpr": exprErr} {
			switch {
			case name == "a bad identifier":
				if !errors.Is(err, ErrInvalidIdentifier) {
					t.Errorf("%s: a bad identifier answered %v", method, err)
				}
			case err == nil || !strings.Contains(err.Error(), "only orm.Inserted and orm.Added are written in place"):
				t.Errorf("%s: %s as an argument answered %v, not the refusal", method, name, err)
			}
		}
	}
}
