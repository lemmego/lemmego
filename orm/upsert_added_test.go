package orm

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Tally is a counter keyed on its natural columns.
type Tally struct {
	Day  string `orm:"primaryKey"`
	Page string `orm:"primaryKey"`
	Hits int
	Note string
}

const tallySchema = `CREATE TABLE tallies (day TEXT, page TEXT, hits INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '', PRIMARY KEY (day, page))`

func tallyHits(t *testing.T, db *DB) map[string]int {
	t.Helper()
	rows, err := db.Model[Tally]().All(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]int, len(rows))
	for _, row := range rows {
		out[row.Day+row.Page] = row.Hits
	}
	return out
}

// orm.Added adds the proposed value to the stored one: two batches over the
// same rows leave their sums.
func TestUpsertBatchAddedAccumulates(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	if _, err := db.SQLDB().Exec(tallySchema); err != nil {
		t.Fatal(err)
	}
	q := db.Model[Tally]()
	conflict := []string{"day", "page"}
	add := map[string]SQLExpr{"hits": Added("hits")}
	if _, err := q.UpsertBatch(ctx, []*Tally{{"d1", "/", 1, ""}, {"d1", "/a", 2, ""}}, conflict, add); err != nil {
		t.Fatal(err)
	}
	if _, err := q.UpsertBatch(ctx, []*Tally{{"d1", "/", 10, ""}, {"d1", "/a", 20, ""}, {"d2", "/", 5, ""}}, conflict, add); err != nil {
		t.Fatal(err)
	}
	got := tallyHits(t, db)
	if got["d1/"] != 11 || got["d1/a"] != 22 || got["d2/"] != 5 || len(got) != 3 {
		t.Fatalf("after two additive batches: %v", got)
	}

	// UpsertExpr takes it too.
	if _, err := q.UpsertExpr(ctx, &Tally{"d2", "/", 4, ""}, conflict, add); err != nil {
		t.Fatal(err)
	}
	if got := tallyHits(t, db); got["d2/"] != 9 {
		t.Fatalf("UpsertExpr with Added: %v", got)
	}
}

// Two rows with one key in a batch whose assignment reads the stored row are
// refused, not collapsed: collapsing would add 2 where the rows add 3.
// Overwriting batches still collapse, the last row winning.
func TestUpsertBatchRefusesDuplicateKeysWhenAnAssignmentReadsTheStoredRow(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	if _, err := db.SQLDB().Exec(tallySchema); err != nil {
		t.Fatal(err)
	}
	q := db.Model[Tally]()
	conflict := []string{"day", "page"}
	duplicated := []*Tally{{"d1", "/", 1, "first"}, {"d1", "/a", 1, ""}, {"d1", "/", 2, "last"}}

	for name, assignments := range map[string]map[string]SQLExpr{
		"Added":                         {"hits": Added("hits")},
		"an expression over the column": {"hits": Expr("hits + ?", 1)},
		"a table-qualified column":      {"hits": Expr("tallies.hits + 1")},
		"one of several assignments":    {"hits": Added("hits"), "note": Inserted("note")},
	} {
		_, err := q.UpsertBatch(ctx, duplicated, conflict, assignments)
		if !errors.Is(err, ErrDuplicateConflictKeys) {
			t.Fatalf("%s: a batch with a repeated key answered %v, want ErrDuplicateConflictKeys", name, err)
		}
		if want := "rows 0 and 2 have the same day, page"; !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %q does not say %q", name, err, want)
		}
	}
	if got := tallyHits(t, db); len(got) != 0 {
		t.Fatalf("a refused batch wrote %v", got)
	}

	for name, assignments := range map[string]map[string]SQLExpr{
		"Inserted":           {"hits": Inserted("hits"), "note": Inserted("note")},
		"a constant":         {"note": Expr("?", "set")},
		"no assignments":     nil,
		"EXCLUDED, explicit": {"hits": Expr(`EXCLUDED."hits"`)},
	} {
		if _, err := q.UpsertBatch(ctx, duplicated, conflict, assignments); err != nil {
			t.Fatalf("%s: an overwriting batch with a repeated key: %v", name, err)
		}
	}
	rows, err := q.Where(Eq("day", "d1"), Eq("page", "/")).All(ctx)
	if err != nil || len(rows) != 1 || rows[0].Hits != 2 {
		t.Fatalf("the collapsed row: %+v, %v", rows, err)
	}
}

func TestAddedSQLOnEachDialect(t *testing.T) {
	for _, c := range []struct {
		dialect Dialect
		want    string
	}{
		{Postgres(), ` ON CONFLICT ("day", "page") DO UPDATE SET "hits" = "tallies"."hits" + EXCLUDED."hits"`},
		{SQLite(), ` ON CONFLICT ("day", "page") DO UPDATE SET "hits" = "hits" + EXCLUDED."hits"`},
		{MySQL(), " AS `orm_new` ON DUPLICATE KEY UPDATE `hits` = `tallies`.`hits` + `orm_new`.`hits`"},
		{MariaDB(), " ON DUPLICATE KEY UPDATE `hits` = `tallies`.`hits` + VALUES(`hits`)"},
	} {
		next := 4
		clause, _, err := testDB(c.dialect).Model[Tally]().batchConflictClause(
			[]string{"day", "page"}, map[string]SQLExpr{"hits": Added("hits")}, &next)
		if err != nil || clause != c.want {
			t.Errorf("%T:\ngot  %q %v\nwant %q", c.dialect, clause, err, c.want)
		}
	}
	if _, err := testDB(Postgres()).Model[Tally]().UpsertBatch(context.Background(),
		[]*Tally{{"d", "/", 1, ""}}, []string{"day", "page"}, map[string]SQLExpr{"hits": Added("hits; --")}); !errors.Is(err, ErrInvalidIdentifier) {
		t.Errorf("a bad column in Added answered %v", err)
	}
}
