package ormconnector

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"lemmego.org/db/dbconfig"
	"lemmego.org/orm"
)

// SDJAuthor is soft-deletable and SDJNote is not, so only the join's filter
// can hide a row.
type SDJAuthor struct {
	ID        int `orm:"primaryKey;autoIncrement"`
	Name      string
	DeletedAt *time.Time
}

func (SDJAuthor) TableName() string { return "orm_sdj_authors" }

type SDJNote struct {
	ID       int `orm:"primaryKey;autoIncrement"`
	AuthorID int
	Body     string
}

func (SDJNote) TableName() string { return "orm_sdj_notes" }

type sdjRow struct {
	ID   int
	Name *string
}

var sdjDDL = map[string][]string{
	"postgres": {
		`DROP TABLE IF EXISTS orm_sdj_notes`,
		`DROP TABLE IF EXISTS orm_sdj_authors`,
		`CREATE TABLE orm_sdj_authors (id SERIAL PRIMARY KEY, name TEXT NOT NULL, deleted_at TIMESTAMP)`,
		`CREATE TABLE orm_sdj_notes (id SERIAL PRIMARY KEY, author_id INTEGER NOT NULL, body TEXT NOT NULL)`,
	},
	"mysql": {
		`DROP TABLE IF EXISTS orm_sdj_notes`,
		`DROP TABLE IF EXISTS orm_sdj_authors`,
		`CREATE TABLE orm_sdj_authors (id INT AUTO_INCREMENT PRIMARY KEY, name VARCHAR(64) NOT NULL, deleted_at DATETIME NULL) ENGINE=InnoDB`,
		`CREATE TABLE orm_sdj_notes (id INT AUTO_INCREMENT PRIMARY KEY, author_id INT NOT NULL, body VARCHAR(64) NOT NULL) ENGINE=InnoDB`,
	},
}

// openSDJBackend holds Ada, Bea, who is soft-deleted, and three notes:
// Ada's, Bea's, and one whose author does not exist.
func openSDJBackend(t *testing.T, b backend) *orm.DB {
	t.Helper()
	dsn := os.Getenv(b.envVar)
	if dsn == "" {
		t.Skipf("set %s to run the %s integration tests", b.envVar, b.name)
	}
	db, err := Connect(dbconfig.Connection{Driver: b.name, URL: dsn, MaxOpenConns: 4})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, statement := range append(sdjDDL[b.family()],
		`INSERT INTO orm_sdj_authors (id, name, deleted_at) VALUES (1, 'Ada', NULL), (2, 'Bea', '2026-01-01 00:00:00')`,
		`INSERT INTO orm_sdj_notes (id, author_id, body) VALUES (1, 1, 'by Ada'), (2, 2, 'by Bea'), (3, 99, 'by nobody')`,
	) {
		if _, err := db.Exec(ctx, statement); err != nil {
			t.Fatalf("%s: %v\nSQL: %s", b.name, err, statement)
		}
	}
	t.Cleanup(func() {
		for _, table := range []string{"orm_sdj_notes", "orm_sdj_authors"} {
			_, _ = db.Exec(context.Background(), "DROP TABLE IF EXISTS "+table)
		}
		db.Close()
	})
	return db
}

// A join to a soft-deletable model leaves its deleted rows out — an inner
// join drops the row joined to one and a left join keeps it with NULLs, its
// filter being in the ON clause — and the WithTrashed joins match them, on
// each database.
func TestIntegrationSoftDeletedJoins(t *testing.T) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			db, ctx := openSDJBackend(t, b), context.Background()
			notes := db.Model[SDJNote]().
				SelectExpr(orm.Expr("orm_sdj_notes.id AS id"), orm.Expr("orm_sdj_authors.name AS name")).
				OrderBy(orm.Asc("orm_sdj_notes.id"))
			on := orm.ColEq("orm_sdj_authors.id", "orm_sdj_notes.author_id")
			aliased := db.Model[SDJNote]().Alias("n").
				SelectExpr(orm.Expr("n.id AS id"), orm.Expr("a.name AS name")).
				OrderBy(orm.Asc("n.id"))
			aliasOn := orm.ColEq("a.id", "n.author_id")

			for _, tc := range []struct {
				name  string
				query *orm.Query[SDJNote]
				want  string
			}{
				{"Join", notes.Join[SDJAuthor](on), "1:Ada"},
				{"LeftJoin", notes.LeftJoin[SDJAuthor](on), "1:Ada,2:-,3:-"},
				{"JoinWithTrashed", notes.JoinWithTrashed[SDJAuthor](on), "1:Ada,2:Bea"},
				{"LeftJoinWithTrashed", notes.LeftJoinWithTrashed[SDJAuthor](on), "1:Ada,2:Bea,3:-"},
				{"JoinAs", aliased.JoinAs[SDJAuthor]("a", aliasOn), "1:Ada"},
				{"LeftJoinAs", aliased.LeftJoinAs[SDJAuthor]("a", aliasOn), "1:Ada,2:-,3:-"},
				{"JoinAsWithTrashed", aliased.JoinAsWithTrashed[SDJAuthor]("a", aliasOn), "1:Ada,2:Bea"},
				{"LeftJoinAsWithTrashed", aliased.LeftJoinAsWithTrashed[SDJAuthor]("a", aliasOn), "1:Ada,2:Bea,3:-"},
			} {
				rows, err := tc.query.As[sdjRow]().All(ctx)
				if err != nil {
					t.Fatalf("%s: %v", tc.name, err)
				}
				out := make([]string, len(rows))
				for i, row := range rows {
					name := "-"
					if row.Name != nil {
						name = *row.Name
					}
					out[i] = strconv.Itoa(row.ID) + ":" + name
				}
				if got := strings.Join(out, ","); got != tc.want {
					rendered, _ := tc.query.SQL()
					t.Errorf("%s: got %s, want %s\n%s", tc.name, got, tc.want, rendered)
				}
			}

			if count, err := db.Model[SDJNote]().LeftJoin[SDJAuthor](on).Count(ctx); err != nil || count != 3 {
				t.Errorf("LeftJoin Count = %d, %v; want 3", count, err)
			}

			// A joined write narrows to the joined model's live rows. The
			// Where is the bulk-write guard's.
			if _, err := db.Model[SDJNote]().Join[SDJAuthor](on).Where(orm.Gt("orm_sdj_notes.id", 0)).
				UpdateAll(ctx, map[string]any{"body": "touched"}); err != nil {
				t.Fatal(err)
			}
			if count, err := db.Model[SDJNote]().Where(orm.Eq("body", "touched")).Count(ctx); err != nil || count != 1 {
				t.Errorf("a joined UpdateAll touched %d, %v; want Ada's note alone", count, err)
			}
			if _, err := db.Model[SDJNote]().JoinWithTrashed[SDJAuthor](on).Where(orm.Gt("orm_sdj_notes.id", 0)).
				UpdateAll(ctx, map[string]any{"body": "touched"}); err != nil {
				t.Fatal(err)
			}
			if count, err := db.Model[SDJNote]().Where(orm.Eq("body", "touched")).Count(ctx); err != nil || count != 2 {
				t.Errorf("a joined UpdateAll with trashed touched %d, %v; want Ada's and Bea's", count, err)
			}
		})
	}
}
