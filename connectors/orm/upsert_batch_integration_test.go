package ormconnector

import (
	"context"
	"os"
	"testing"

	"lemmego.org/db/dbconfig"
	"lemmego.org/orm"
)

// PageView is keyed on its natural columns, which a batch upsert conflicts on.
type PageView struct {
	Day   string `orm:"primaryKey"`
	Page  string `orm:"primaryKey"`
	Views int
}

func (PageView) TableName() string { return "orm_page_views" }

func TestIntegrationUpsertBatch(t *testing.T) {
	ddl := map[string]string{
		"postgres": `CREATE TABLE orm_page_views (day TEXT, page TEXT, views INTEGER NOT NULL, PRIMARY KEY (day, page))`,
		"mysql":    `CREATE TABLE orm_page_views (day VARCHAR(16), page VARCHAR(64), views INT NOT NULL, PRIMARY KEY (day, page)) ENGINE=InnoDB`,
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
				_, _ = db.Exec(context.Background(), "DROP TABLE IF EXISTS orm_page_views")
				db.Close()
			})
			for _, statement := range []string{"DROP TABLE IF EXISTS orm_page_views", ddl[b.family()]} {
				if _, err := db.Exec(ctx, statement); err != nil {
					t.Fatal(err)
				}
			}

			q := db.Model[PageView]()
			conflict := []string{"day", "page"}
			add := map[string]orm.SQLExpr{"views": orm.Inserted("views")}
			if _, err := q.UpsertBatch(ctx, []*PageView{{"d1", "/", 1}, {"d1", "/a", 2}}, conflict, add); err != nil {
				t.Fatal(err)
			}
			// /a twice: the last proposal wins, in one statement — which
			// PostgreSQL would otherwise refuse.
			if _, err := q.UpsertBatch(ctx, []*PageView{{"d1", "/a", 5}, {"d1", "/a", 7}, {"d2", "/", 3}}, conflict, add); err != nil {
				t.Fatal(err)
			}
			if _, err := q.UpsertBatch(ctx, []*PageView{{"d1", "/", 100}}, conflict, nil); err != nil {
				t.Fatal(err)
			}
			got, err := q.OrderBy(orm.Asc("day"), orm.Asc("page")).All(ctx)
			if err != nil {
				t.Fatal(err)
			}
			want := []PageView{{"d1", "/", 1}, {"d1", "/a", 7}, {"d2", "/", 3}}
			if len(got) != len(want) {
				t.Fatalf("got %+v", got)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("got %+v, want %+v", got, want)
				}
			}

			// An UpsertExpr with Inserted, which on MySQL names the row alias.
			_, err = q.UpsertExpr(ctx, &PageView{"d2", "/", 4}, conflict,
				map[string]orm.SQLExpr{"views": orm.Inserted("views")})
			if err != nil {
				t.Fatal(err)
			}
			row, err := q.Find(ctx, "d2", "/")
			if err != nil || row.Views != 4 {
				t.Fatalf("UpsertExpr with Inserted: %+v, %v", row, err)
			}
		})
	}
}
