package orm

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TableRule is one model for several tables of the same shape, each named
// with Table. Its own table, table_rules, is never created: a statement
// that fell back to it fails rather than landing in the wrong place.
type TableRule struct {
	ID        int `orm:"primaryKey;autoIncrement"`
	Name      string
	Hits      int
	DeletedAt *time.Time
	Notes     []TableRuleNote `orm:"hasMany:RuleID"`
}

type TableRuleNote struct {
	ID     int `orm:"primaryKey;autoIncrement"`
	RuleID int
	Body   string
}

func openTableRuleDB(t *testing.T) *DB {
	t.Helper()
	sqlDB, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDB.Close() })
	if _, err := sqlDB.Exec(`
CREATE TABLE rules_a (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, hits INTEGER NOT NULL, deleted_at DATETIME);
CREATE TABLE rules_b (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, hits INTEGER NOT NULL, deleted_at DATETIME);
CREATE TABLE table_rule_notes (id INTEGER PRIMARY KEY AUTOINCREMENT, rule_id INTEGER NOT NULL, body TEXT NOT NULL);
`); err != nil {
		t.Fatal(err)
	}
	return Open(sqlDB, SQLite())
}

// tableRows renders a table as "name:hits" in name order, a trashed row
// marked with a trailing *, read with SQL of its own rather than the ORM.
func tableRows(t *testing.T, db *DB, table string) string {
	t.Helper()
	rows, err := db.SQLDB().Query("SELECT name, hits, deleted_at IS NOT NULL FROM " + table + " ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		var hits int
		var trashed bool
		if err := rows.Scan(&name, &hits, &trashed); err != nil {
			t.Fatal(err)
		}
		row := fmt.Sprintf("%s:%d", name, hits)
		if trashed {
			row += "*"
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, ",")
}

// Every terminal of a query given Table writes and reads the table it
// names. Create, CreateBatch, CreateIf, the upserts, InsertIgnore, Update,
// Delete and Restore wrote to the model's own table whatever Table said,
// while the reads, UpdateAll and DeleteAll honoured it.
func TestTableNamesTheTableOfEveryTerminal(t *testing.T) {
	db, ctx := openTableRuleDB(t), context.Background()
	a := func() *Query[TableRule] { return db.Model[TableRule]().Table("rules_a") }
	b := func() *Query[TableRule] { return db.Model[TableRule]().Table("rules_b") }
	state := func(t *testing.T, wantA, wantB string) {
		t.Helper()
		if got := tableRows(t, db, "rules_a"); got != wantA {
			t.Fatalf("rules_a = %q, want %q", got, wantA)
		}
		if got := tableRows(t, db, "rules_b"); got != wantB {
			t.Fatalf("rules_b = %q, want %q", got, wantB)
		}
	}

	x := &TableRule{Name: "x", Hits: 1}
	if _, err := a().Create(ctx, x); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if x.ID != 1 {
		t.Fatalf("Create wrote back id %d, want 1", x.ID)
	}
	if _, err := b().CreateBatch(ctx, []*TableRule{{Name: "y", Hits: 2}, {Name: "z", Hits: 3}}); err != nil {
		t.Fatalf("CreateBatch: %v", err)
	}
	state(t, "x:1", "y:2,z:3")

	if _, err := a().Upsert(ctx, &TableRule{Name: "x", Hits: 10}, []string{"name"}, "hits"); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if _, err := b().InsertIgnore(ctx, &TableRule{Name: "y", Hits: 99}, "name"); err != nil {
		t.Fatalf("InsertIgnore of a present row: %v", err)
	}
	if _, err := b().InsertIgnore(ctx, &TableRule{Name: "w", Hits: 4}, "name"); err != nil {
		t.Fatalf("InsertIgnore of a new row: %v", err)
	}
	state(t, "x:10", "w:4,y:2,z:3")

	if _, err := a().UpsertExpr(ctx, &TableRule{Name: "x", Hits: 5}, []string{"name"},
		map[string]SQLExpr{"hits": Inserted("hits")}); err != nil {
		t.Fatalf("UpsertExpr: %v", err)
	}
	if _, err := b().UpsertBatch(ctx, []*TableRule{{Name: "z", Hits: 30}}, []string{"name"},
		map[string]SQLExpr{"hits": Inserted("hits")}); err != nil {
		t.Fatalf("UpsertBatch: %v", err)
	}
	state(t, "x:5", "w:4,y:2,z:30")

	if err := db.Transaction(ctx, func(tx *Tx) error {
		guard := tx.Model[TableRule]().Table("rules_b").Where(Eq("name", "y"))
		_, err := CreateIf(ctx, tx.Model[TableRule]().Table("rules_a"), &TableRule{Name: "v", Hits: 7}, guard)
		return err
	}); err != nil {
		t.Fatalf("CreateIf: %v", err)
	}
	if _, err := InsertSelect(ctx, b(), []string{"name", "hits"}, a().Select("name", "hits").Where(Eq("name", "v"))); err != nil {
		t.Fatalf("InsertSelect: %v", err)
	}
	state(t, "v:7,x:5", "v:7,w:4,y:2,z:30")

	// Reads.
	found, err := a().Find(ctx, x.ID)
	if err != nil || found.Name != "x" {
		t.Fatalf("Find = %+v, %v", found, err)
	}
	if first, err := b().OrderBy(Desc("hits")).First(ctx); err != nil || first.Name != "z" {
		t.Fatalf("First = %+v, %v", first, err)
	}
	if all, err := b().OrderBy(Asc("name")).All(ctx); err != nil || len(all) != 4 || all[1].Name != "w" {
		t.Fatalf("All = %+v, %v", all, err)
	}
	if n, err := a().Count(ctx); err != nil || n != 2 {
		t.Fatalf("Count = %d, %v", n, err)
	}
	if found, err := b().Where(Eq("name", "w")).Exists(ctx); err != nil || !found {
		t.Fatalf("Exists = %v, %v", found, err)
	}
	if names, err := b().OrderBy(Asc("name")).Pluck[string](ctx, "name"); err != nil || strings.Join(names, ",") != "v,w,y,z" {
		t.Fatalf("Pluck = %v, %v", names, err)
	}
	if sum, err := b().Sum[int64](ctx, "hits"); err != nil || sum != 43 {
		t.Fatalf("Sum = %d, %v", sum, err)
	}
	if page, err := b().OrderBy(Asc("name")).Paginate(ctx, 2, 3); err != nil || page.Total != 4 || len(page.Items) != 1 || page.Items[0].Name != "z" {
		t.Fatalf("Paginate = %+v, %v", page, err)
	}
	if page, err := a().OrderBy(Asc("name")).SimplePaginate(ctx, 1, 1); err != nil || !page.HasMore || page.Items[0].Name != "v" {
		t.Fatalf("SimplePaginate = %+v, %v", page, err)
	}

	// Writes from an entity, and bulk writes.
	found.Hits = 11
	if _, err := a().Update(ctx, found); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if _, err := b().Where(Eq("name", "y")).UpdateAll(ctx, map[string]any{"hits": 20}); err != nil {
		t.Fatalf("UpdateAll: %v", err)
	}
	state(t, "v:7,x:11", "v:7,w:4,y:20,z:30")

	v, err := a().Where(Eq("name", "v")).First(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a().Delete(ctx, v); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := b().Where(Eq("name", "z")).DeleteAll(ctx); err != nil {
		t.Fatalf("DeleteAll: %v", err)
	}
	state(t, "v:7*,x:11", "v:7,w:4,y:20,z:30*")
	if n, _ := a().Count(ctx); n != 1 {
		t.Fatalf("Count after a soft delete = %d, want 1", n)
	}
	if n, _ := a().WithTrashed().Count(ctx); n != 2 {
		t.Fatalf("WithTrashed().Count = %d, want 2", n)
	}
	if _, err := a().Restore(ctx, v); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	w, err := b().Where(Eq("name", "w")).First(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b().ForceDelete(ctx, w); err != nil {
		t.Fatalf("ForceDelete: %v", err)
	}
	if _, err := b().Where(Eq("name", "v")).ForceDeleteAll(ctx); err != nil {
		t.Fatalf("ForceDeleteAll: %v", err)
	}
	state(t, "v:7,x:11", "y:20,z:30*")
}

// A relation loaded with With comes from the related model's own table:
// Table renames the query's rows, not what they relate to, and the parents'
// keys are what the children are matched by, whichever table they came
// from.
func TestWithOnATableQueryLoadsFromTheRelatedModelsTable(t *testing.T) {
	db, ctx := openTableRuleDB(t), context.Background()
	if _, err := db.SQLDB().Exec(`
INSERT INTO rules_b (id, name, hits) VALUES (4, 'b4', 0);
INSERT INTO table_rule_notes (rule_id, body) VALUES (4, 'first'), (4, 'second'), (5, 'other');
`); err != nil {
		t.Fatal(err)
	}
	rule, err := db.Model[TableRule]().Table("rules_b").With("Notes").Find(ctx, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(rule.Notes) != 2 || rule.Notes[0].Body != "first" {
		t.Fatalf("Notes = %+v, want first and second", rule.Notes)
	}
}

// A derived table is read, never written: an entity write on a FromSub
// query is refused, as UpdateAll and DeleteAll on one are.
func TestAnEntityWriteOnADerivedTableIsRefused(t *testing.T) {
	db, ctx := openTableRuleDB(t), context.Background()
	derived := db.Model[TableRule]().FromSub("t", db.Model[TableRule]().Table("rules_a").Select("id", "name", "hits", "deleted_at"))
	if _, err := derived.Create(ctx, &TableRule{Name: "x", Hits: 1}); err == nil || !strings.Contains(err.Error(), "derived table") {
		t.Fatalf("Create on FromSub = %v, want the derived-table error", err)
	}
	if _, err := derived.Update(ctx, &TableRule{ID: 1, Name: "x"}); err == nil || !strings.Contains(err.Error(), "derived table") {
		t.Fatalf("Update on FromSub = %v, want the derived-table error", err)
	}
}
