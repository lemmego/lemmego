package ormconnector

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"lemmego.org/db/dbconfig"
	"lemmego.org/orm"
)

// TableRule is one model for two tables of the same shape, each named with
// Table. Its own table, orm_table_rules, is never created: a statement that
// fell back to it fails rather than landing in the wrong place.
type TableRule struct {
	ID        int `orm:"primaryKey;autoIncrement"`
	Name      string
	Hits      int
	DeletedAt *time.Time
}

func (TableRule) TableName() string { return "orm_table_rules" }

var tableRuleDDL = map[string]string{
	"postgres": `CREATE TABLE %s (id SERIAL PRIMARY KEY, name TEXT NOT NULL UNIQUE, hits INTEGER NOT NULL, deleted_at TIMESTAMP)`,
	"mysql":    `CREATE TABLE %s (id INT AUTO_INCREMENT PRIMARY KEY, name VARCHAR(32) NOT NULL UNIQUE, hits INT NOT NULL, deleted_at DATETIME(6) NULL) ENGINE=InnoDB`,
}

// Every terminal of a query given Table writes and reads the table it
// names, on each server. Create, CreateBatch, CreateIf, the upserts,
// InsertIgnore, Update, Delete and Restore wrote to the model's own table
// whatever Table said, while the reads, UpdateAll and DeleteAll honoured it.
func TestIntegrationTableNamesTheTableOfEveryTerminal(t *testing.T) {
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
			tables := []string{"orm_rules_a", "orm_rules_b", "orm_table_rules"}
			drop := func() {
				for _, table := range tables {
					_, _ = db.Exec(context.Background(), "DROP TABLE IF EXISTS "+table)
				}
			}
			t.Cleanup(func() { drop(); db.Close() })
			drop()
			for _, table := range tables[:2] {
				if _, err := db.Exec(ctx, fmt.Sprintf(tableRuleDDL[b.family()], table)); err != nil {
					t.Fatal(err)
				}
			}

			rows := func(t *testing.T, table string) string {
				t.Helper()
				result, err := db.SQLDB().QueryContext(ctx, "SELECT name, hits, deleted_at IS NOT NULL FROM "+table+" ORDER BY name")
				if err != nil {
					t.Fatal(err)
				}
				defer result.Close()
				var out []string
				for result.Next() {
					var name string
					var hits int
					var trashed bool
					if err := result.Scan(&name, &hits, &trashed); err != nil {
						t.Fatal(err)
					}
					row := fmt.Sprintf("%s:%d", name, hits)
					if trashed {
						row += "*"
					}
					out = append(out, row)
				}
				return strings.Join(out, ",")
			}
			state := func(t *testing.T, wantA, wantB string) {
				t.Helper()
				if got := rows(t, "orm_rules_a"); got != wantA {
					t.Fatalf("orm_rules_a = %q, want %q", got, wantA)
				}
				if got := rows(t, "orm_rules_b"); got != wantB {
					t.Fatalf("orm_rules_b = %q, want %q", got, wantB)
				}
			}
			a := func() *orm.Query[TableRule] { return db.Model[TableRule]().Table("orm_rules_a") }
			bq := func() *orm.Query[TableRule] { return db.Model[TableRule]().Table("orm_rules_b") }

			x := &TableRule{Name: "x", Hits: 1}
			if _, err := a().Create(ctx, x); err != nil {
				t.Fatalf("Create: %v", err)
			}
			if x.ID != 1 {
				t.Fatalf("Create wrote back id %d, want 1", x.ID)
			}
			if _, err := bq().CreateBatch(ctx, []*TableRule{{Name: "y", Hits: 2}, {Name: "z", Hits: 3}}); err != nil {
				t.Fatalf("CreateBatch: %v", err)
			}
			state(t, "x:1", "y:2,z:3")

			if _, err := a().Upsert(ctx, &TableRule{Name: "x", Hits: 10}, []string{"name"}, "hits"); err != nil {
				t.Fatalf("Upsert: %v", err)
			}
			if _, err := bq().InsertIgnore(ctx, &TableRule{Name: "y", Hits: 99}, "name"); err != nil {
				t.Fatalf("InsertIgnore of a present row: %v", err)
			}
			if _, err := bq().InsertIgnore(ctx, &TableRule{Name: "w", Hits: 4}, "name"); err != nil {
				t.Fatalf("InsertIgnore of a new row: %v", err)
			}
			state(t, "x:10", "w:4,y:2,z:3")

			if _, err := a().UpsertExpr(ctx, &TableRule{Name: "x", Hits: 5}, []string{"name"},
				map[string]orm.SQLExpr{"hits": orm.Inserted("hits")}); err != nil {
				t.Fatalf("UpsertExpr: %v", err)
			}
			if _, err := bq().UpsertBatch(ctx, []*TableRule{{Name: "z", Hits: 30}}, []string{"name"},
				map[string]orm.SQLExpr{"hits": orm.Inserted("hits")}); err != nil {
				t.Fatalf("UpsertBatch: %v", err)
			}
			state(t, "x:5", "w:4,y:2,z:30")

			if err := db.Transaction(ctx, func(tx *orm.Tx) error {
				guard := tx.Model[TableRule]().Table("orm_rules_b").Where(orm.Eq("name", "y"))
				if _, err := orm.CreateIf(ctx, tx.Model[TableRule]().Table("orm_rules_a"), &TableRule{Name: "v", Hits: 7}, guard); err != nil {
					return fmt.Errorf("CreateIf: %w", err)
				}
				// A locking read takes its rows from the named table too.
				locked, err := tx.Model[TableRule]().Table("orm_rules_b").Where(orm.Eq("name", "w")).ForUpdate().First(ctx)
				if err != nil || locked.Hits != 4 {
					return fmt.Errorf("ForUpdate().First = %+v, %v", locked, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := orm.InsertSelect(ctx, bq(), []string{"name", "hits"}, a().Select("name", "hits").Where(orm.Eq("name", "v"))); err != nil {
				t.Fatalf("InsertSelect: %v", err)
			}
			state(t, "v:7,x:5", "v:7,w:4,y:2,z:30")

			// Reads.
			found, err := a().Find(ctx, x.ID)
			if err != nil || found.Name != "x" {
				t.Fatalf("Find = %+v, %v", found, err)
			}
			if first, err := bq().OrderBy(orm.Desc("hits")).First(ctx); err != nil || first.Name != "z" {
				t.Fatalf("First = %+v, %v", first, err)
			}
			if all, err := bq().OrderBy(orm.Asc("name")).All(ctx); err != nil || len(all) != 4 || all[1].Name != "w" {
				t.Fatalf("All = %+v, %v", all, err)
			}
			if n, err := a().Count(ctx); err != nil || n != 2 {
				t.Fatalf("Count = %d, %v", n, err)
			}
			if found, err := bq().Where(orm.Eq("name", "w")).Exists(ctx); err != nil || !found {
				t.Fatalf("Exists = %v, %v", found, err)
			}
			if names, err := bq().OrderBy(orm.Asc("name")).Pluck[string](ctx, "name"); err != nil || strings.Join(names, ",") != "v,w,y,z" {
				t.Fatalf("Pluck = %v, %v", names, err)
			}
			if sum, err := bq().Sum[int64](ctx, "hits"); err != nil || sum != 43 {
				t.Fatalf("Sum = %d, %v", sum, err)
			}
			if page, err := bq().OrderBy(orm.Asc("name")).Paginate(ctx, 2, 3); err != nil || page.Total != 4 || len(page.Items) != 1 || page.Items[0].Name != "z" {
				t.Fatalf("Paginate = %+v, %v", page, err)
			}

			// Writes from an entity, and bulk writes.
			found.Hits = 11
			if _, err := a().Update(ctx, found); err != nil {
				t.Fatalf("Update: %v", err)
			}
			if _, err := bq().Where(orm.Eq("name", "y")).UpdateAll(ctx, map[string]any{"hits": 20}); err != nil {
				t.Fatalf("UpdateAll: %v", err)
			}
			state(t, "v:7,x:11", "v:7,w:4,y:20,z:30")

			v, err := a().Where(orm.Eq("name", "v")).First(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a().Delete(ctx, v); err != nil {
				t.Fatalf("Delete: %v", err)
			}
			if _, err := bq().Where(orm.Eq("name", "z")).DeleteAll(ctx); err != nil {
				t.Fatalf("DeleteAll: %v", err)
			}
			state(t, "v:7*,x:11", "v:7,w:4,y:20,z:30*")
			if _, err := a().Restore(ctx, v); err != nil {
				t.Fatalf("Restore: %v", err)
			}
			w, err := bq().Where(orm.Eq("name", "w")).First(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := bq().ForceDelete(ctx, w); err != nil {
				t.Fatalf("ForceDelete: %v", err)
			}
			if _, err := bq().Where(orm.Eq("name", "v")).ForceDeleteAll(ctx); err != nil {
				t.Fatalf("ForceDeleteAll: %v", err)
			}
			state(t, "v:7,x:11", "y:20,z:30*")
		})
	}
}
