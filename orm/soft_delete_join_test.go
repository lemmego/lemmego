package orm

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"testing"
	"time"
)

// JoinAuthor is soft-deletable; JoinNote is not, so a filter on the notes'
// side cannot be what hides a row.
type JoinAuthor struct {
	ID        int `orm:"primaryKey;autoIncrement"`
	Name      string
	DeletedAt *time.Time
}

type JoinNote struct {
	ID       int `orm:"primaryKey;autoIncrement"`
	AuthorID int
	Body     string
}

// noteAuthor is a note with its author's name, NULL when the join found none.
type noteAuthor struct {
	ID   int
	Name *string
}

// openJoinDB holds Ada, Bea, who is soft-deleted, and three notes: Ada's,
// Bea's, and one whose author does not exist.
func openJoinDB(t *testing.T) *DB {
	t.Helper()
	sqlDB, err := sql.Open("sqlite3_counting", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDB.Close() })
	if _, err := sqlDB.Exec(`
CREATE TABLE join_authors (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, deleted_at DATETIME);
CREATE TABLE join_notes (id INTEGER PRIMARY KEY AUTOINCREMENT, author_id INTEGER NOT NULL, body TEXT NOT NULL);
INSERT INTO join_authors (id, name, deleted_at) VALUES (1, 'Ada', NULL), (2, 'Bea', '2026-01-01 00:00:00');
INSERT INTO join_notes (id, author_id, body) VALUES (1, 1, 'by Ada'), (2, 2, 'by Bea'), (3, 99, 'by nobody');
`); err != nil {
		t.Fatal(err)
	}
	return Open(sqlDB, SQLite())
}

// joinedNotes runs q, which selects a note's id and its author's name, in
// note order, and renders it as "1:Ada,2:-,3:-".
func joinedNotes(t *testing.T, q *Query[JoinNote]) string {
	t.Helper()
	rows, err := q.OrderBy(Asc(q.reference() + ".id")).As[noteAuthor]().All(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(rows))
	for i, row := range rows {
		name := "-"
		if row.Name != nil {
			name = *row.Name
		}
		out[i] = strconv.Itoa(row.ID) + ":" + name
	}
	return strings.Join(out, ",")
}

// TestAJoinedModelsSoftDeletedRowsDoNotMatch: a join to a soft-deletable
// model leaves its deleted rows out — an inner join drops the row joined to
// one, and a left join keeps it with NULLs, as it keeps a row with nothing
// to join, because the filter is in the ON clause and not the WHERE. The
// WithTrashed joins match them. Before, a join carried no filter for the
// joined model at all, so a deleted author's name was on every joined row.
func TestAJoinedModelsSoftDeletedRowsDoNotMatch(t *testing.T) {
	db := openJoinDB(t)
	notes := db.Model[JoinNote]().SelectExpr(Expr(`"join_notes"."id" AS id`), Expr(`"join_authors"."name" AS name`))
	on := ColEq("join_authors.id", "join_notes.author_id")
	aliased := db.Model[JoinNote]().Alias("n").SelectExpr(Expr(`"n"."id" AS id`), Expr(`"a"."name" AS name`))
	aliasOn := ColEq("a.id", "n.author_id")

	for _, tc := range []struct {
		name  string
		query *Query[JoinNote]
		want  string
	}{
		{"Join", notes.Join[JoinAuthor](on), "1:Ada"},
		{"LeftJoin", notes.LeftJoin[JoinAuthor](on), "1:Ada,2:-,3:-"},
		{"JoinWithTrashed", notes.JoinWithTrashed[JoinAuthor](on), "1:Ada,2:Bea"},
		{"LeftJoinWithTrashed", notes.LeftJoinWithTrashed[JoinAuthor](on), "1:Ada,2:Bea,3:-"},
		{"JoinAs", aliased.JoinAs[JoinAuthor]("a", aliasOn), "1:Ada"},
		{"LeftJoinAs", aliased.LeftJoinAs[JoinAuthor]("a", aliasOn), "1:Ada,2:-,3:-"},
		{"JoinAsWithTrashed", aliased.JoinAsWithTrashed[JoinAuthor]("a", aliasOn), "1:Ada,2:Bea"},
		{"LeftJoinAsWithTrashed", aliased.LeftJoinAsWithTrashed[JoinAuthor]("a", aliasOn), "1:Ada,2:Bea,3:-"},
		// The query's own WithTrashed is the notes', and leaves the join's
		// filter where it was.
		{"WithTrashed on the query", notes.WithTrashed().LeftJoin[JoinAuthor](on), "1:Ada,2:-,3:-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := joinedNotes(t, tc.query); got != tc.want {
				rendered, _ := tc.query.SQL()
				t.Fatalf("got %s, want %s\n%s", got, tc.want, rendered)
			}
		})
	}

	// A left join counts every base row.
	if count, err := notes.LeftJoin[JoinAuthor](on).Count(context.Background()); err != nil || count != 3 {
		t.Fatalf("LeftJoin Count = %d, %v; want 3", count, err)
	}
}

// TestTheJoinedFilterIsInTheOnClause pins where the filter goes: in the
// join's ON, named by the joined table or its alias, and never the WHERE —
// where it would make a left join an inner one.
func TestTheJoinedFilterIsInTheOnClause(t *testing.T) {
	db := testDB(SQLite())
	for _, tc := range []struct {
		name  string
		query *Query[JoinNote]
		on    string
	}{
		{"LeftJoin", db.Model[JoinNote]().LeftJoin[JoinAuthor](ColEq("join_authors.id", "join_notes.author_id")),
			`LEFT JOIN "join_authors" ON ("join_authors"."id" = "join_notes"."author_id") AND ("join_authors"."deleted_at" IS NULL)`},
		{"Join", db.Model[JoinNote]().Join[JoinAuthor](ColEq("join_authors.id", "join_notes.author_id")),
			`INNER JOIN "join_authors" ON ("join_authors"."id" = "join_notes"."author_id") AND ("join_authors"."deleted_at" IS NULL)`},
		{"LeftJoinAs", db.Model[JoinNote]().Alias("n").LeftJoinAs[JoinAuthor]("a", ColEq("a.id", "n.author_id")),
			`LEFT JOIN "join_authors" AS "a" ON ("a"."id" = "n"."author_id") AND ("a"."deleted_at" IS NULL)`},
	} {
		rendered, _ := tc.query.SQL()
		if !strings.Contains(rendered, tc.on) {
			t.Errorf("%s: want %s in\n%s", tc.name, tc.on, rendered)
		}
		if strings.Contains(rendered, "WHERE") {
			t.Errorf("%s: a WHERE where there should be none:\n%s", tc.name, rendered)
		}
	}
	trashed, _ := db.Model[JoinNote]().LeftJoinWithTrashed[JoinAuthor](ColEq("join_authors.id", "join_notes.author_id")).SQL()
	if strings.Contains(trashed, "deleted_at") {
		t.Errorf("LeftJoinWithTrashed filters deleted rows:\n%s", trashed)
	}
	// The query's own model's filter stays in the WHERE, where it belongs.
	own, _ := db.Model[JoinAuthor]().LeftJoin[JoinNote](ColEq("join_notes.author_id", "join_authors.id")).SQL()
	if !strings.HasSuffix(own, `WHERE "join_authors"."deleted_at" IS NULL`) || strings.Contains(own, `AND ("join_notes"`) {
		t.Errorf("the query's own filter moved:\n%s", own)
	}
}

// TestAJoinedWriteSkipsSoftDeletedRows: a joined UpdateAll narrows by the
// joined model's live rows, since its ON condition carries the filter.
func TestAJoinedWriteSkipsSoftDeletedRows(t *testing.T) {
	db, ctx := openJoinDB(t), context.Background()
	// The Where is the bulk-write guard's: a join is not consent to rewrite
	// a whole table.
	if _, err := db.Model[JoinNote]().Join[JoinAuthor](ColEq("join_authors.id", "join_notes.author_id")).
		Where(Gt("join_notes.id", 0)).UpdateAll(ctx, map[string]any{"body": "touched"}); err != nil {
		t.Fatal(err)
	}
	touched, err := db.Model[JoinNote]().Where(Eq("body", "touched")).Pluck[int](ctx, "id")
	if err != nil {
		t.Fatal(err)
	}
	if len(touched) != 1 || touched[0] != 1 {
		t.Fatalf("touched %v, want Ada's note alone", touched)
	}
	if _, err := db.Model[JoinNote]().JoinWithTrashed[JoinAuthor](ColEq("join_authors.id", "join_notes.author_id")).
		Where(Gt("join_notes.id", 0)).UpdateAll(ctx, map[string]any{"body": "touched"}); err != nil {
		t.Fatal(err)
	}
	if count, err := db.Model[JoinNote]().Where(Eq("body", "touched")).Count(ctx); err != nil || count != 2 {
		t.Fatalf("with trashed, touched %d, %v; want Ada's and Bea's", count, err)
	}
}
