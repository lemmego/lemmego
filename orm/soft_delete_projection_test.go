package orm

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"testing"
	"time"
)

// authorRow is a projection, not a model: a row type whose DeletedAt is a
// column to read like any other.
type authorRow struct {
	ID        int
	Name      string
	DeletedAt *time.Time
}

// authorNullRow carries the deletion as a sql.NullTime, the other nullable
// time the conventional name is detected on.
type authorNullRow struct {
	ID        int
	DeletedAt sql.NullTime
}

// renderAuthors renders rows as "1:-,2:2026-01-01", the date each author
// was deleted or - when they were not.
func renderAuthors(rows []authorRow) string {
	out := make([]string, len(rows))
	for i, row := range rows {
		deleted := "-"
		if row.DeletedAt != nil {
			deleted = row.DeletedAt.UTC().Format(time.DateOnly)
		}
		out[i] = strconv.Itoa(row.ID) + ":" + deleted
	}
	return strings.Join(out, ",")
}

// TestAProjectionsDeletedAtIsReadAndNeverFilters: a DeletedAt on a type that
// is the shape of a result rather than the model of the table read is a
// column — Raw and As scan it, and a FromSub over it keeps every row its
// subquery chose. Before, FromSub put the shape's deleted_at IS NULL on the
// derived table, so a trashed row the subquery asked for never came back
// and every DeletedAt read was nil, and a derived table without the column
// failed to run.
func TestAProjectionsDeletedAtIsReadAndNeverFilters(t *testing.T) {
	db, ctx := openJoinDB(t), context.Background()
	const all = "1:-,2:2026-01-01"

	raw, err := db.Raw[authorRow](`SELECT id, name, deleted_at FROM join_authors ORDER BY id`).All(ctx)
	if err != nil || renderAuthors(raw) != all {
		t.Fatalf("Raw = %s, %v; want %s", renderAuthors(raw), err, all)
	}
	nulls, err := db.Raw[authorNullRow](`SELECT id, deleted_at FROM join_authors ORDER BY id`).All(ctx)
	if err != nil || len(nulls) != 2 || nulls[0].DeletedAt.Valid || !nulls[1].DeletedAt.Valid {
		t.Fatalf("Raw into sql.NullTime = %+v, %v; want Bea's set alone", nulls, err)
	}

	as, err := db.Model[JoinAuthor]().WithTrashed().OrderBy(Asc("id")).As[authorRow]().All(ctx)
	if err != nil || renderAuthors(as) != all {
		t.Fatalf("As = %s, %v; want %s", renderAuthors(as), err, all)
	}

	trashed := db.Model[JoinAuthor]().WithTrashed().Select("id", "name", "deleted_at")
	derived := db.Model[authorRow]().FromSub("t", trashed).OrderBy(Asc("id"))
	rows, err := derived.All(ctx)
	if err != nil || renderAuthors(rows) != all {
		rendered, _ := derived.SQL()
		t.Fatalf("FromSub = %s, %v; want %s\n%s", renderAuthors(rows), err, all, rendered)
	}
	if count, err := derived.Count(ctx); err != nil || count != 2 {
		t.Fatalf("FromSub Count = %d, %v; want 2", count, err)
	}
	// The subquery's own model still decides: without WithTrashed it leaves
	// Bea out, and the outer query has nothing to add.
	live, err := db.Model[authorRow]().FromSub("t", db.Model[JoinAuthor]().Select("id", "name", "deleted_at")).All(ctx)
	if err != nil || renderAuthors(live) != "1:-" {
		t.Fatalf("FromSub over live authors = %s, %v; want 1:-", renderAuthors(live), err)
	}
	// A derived table with no deleted_at at all is no error.
	type nameRow struct {
		Name      string
		DeletedAt *time.Time
	}
	names, err := db.Model[nameRow]().FromSub("t", db.Model[JoinAuthor]().WithTrashed().Select("name")).Pluck[string](ctx, "name")
	if err != nil || len(names) != 2 {
		t.Fatalf("FromSub without deleted_at = %v, %v; want both names", names, err)
	}
	if rendered, _ := derived.WithTrashed().SQL(); strings.Contains(rendered, "IS NULL") {
		t.Fatalf("FromSub filters its derived table:\n%s", rendered)
	}
	if rendered, _ := derived.OnlyTrashed().SQL(); strings.Contains(rendered, "IS NOT NULL") {
		t.Fatalf("FromSub's OnlyTrashed filters its derived table:\n%s", rendered)
	}
}

// TestOneTypeAsModelAndAsProjection: JoinAuthor is a soft-deletable model,
// and the same type read as the shape of a raw result or a derived table
// takes every row and its deleted_at — in whichever order the roles come,
// since the metadata and the scan plans are cached per type and the filter
// belongs to the query rather than either.
func TestOneTypeAsModelAndAsProjection(t *testing.T) {
	db, ctx := openJoinDB(t), context.Background()
	render := func(rows []JoinAuthor) string {
		out := make([]string, len(rows))
		for i, row := range rows {
			out[i] = renderAuthors([]authorRow{{ID: row.ID, DeletedAt: row.DeletedAt}})
		}
		return strings.Join(out, ",")
	}
	model := func() {
		t.Helper()
		rows, err := db.Model[JoinAuthor]().OrderBy(Asc("id")).All(ctx)
		if err != nil || render(rows) != "1:-" {
			t.Fatalf("as a model = %s, %v; want 1:-", render(rows), err)
		}
		if count, err := db.Model[JoinAuthor]().Count(ctx); err != nil || count != 1 {
			t.Fatalf("as a model Count = %d, %v; want 1", count, err)
		}
	}
	const all = "1:-,2:2026-01-01"

	model()
	raw, err := db.Raw[JoinAuthor](`SELECT id, name, deleted_at FROM join_authors ORDER BY id`).All(ctx)
	if err != nil || render(raw) != all {
		t.Fatalf("Raw = %s, %v; want %s", render(raw), err, all)
	}
	derived, err := db.Model[JoinAuthor]().FromSub("t", db.Model[JoinAuthor]().WithTrashed()).OrderBy(Asc("id")).All(ctx)
	if err != nil || render(derived) != all {
		t.Fatalf("FromSub = %s, %v; want %s", render(derived), err, all)
	}
	model()

	// Deleting and restoring it as a model are still an UPDATE of deleted_at.
	ada, err := db.Model[JoinAuthor]().Find(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Model[JoinAuthor]().Delete(ctx, ada); err != nil {
		t.Fatal(err)
	}
	if count, err := db.Model[JoinAuthor]().WithTrashed().Count(ctx); err != nil || count != 2 {
		t.Fatalf("after Delete, with trashed = %d, %v; want both rows kept", count, err)
	}
	if count, err := db.Model[JoinAuthor]().Count(ctx); err != nil || count != 0 {
		t.Fatalf("after Delete = %d, %v; want none live", count, err)
	}
	if _, err := db.Model[JoinAuthor]().Restore(ctx, ada); err != nil {
		t.Fatal(err)
	}
	model()
}
