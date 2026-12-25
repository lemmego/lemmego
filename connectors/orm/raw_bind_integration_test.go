package ormconnector

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"lemmego.org/db/dbconfig"
	"lemmego.org/orm"
)

// Hand-written SQL with ? placeholders against each real server: strings,
// quoted names and comments holding a ?, IN lists, and each database's own
// quoting — dollar quotes, E'' strings and jsonb ?? on PostgreSQL,
// backslash escapes and # comments on MySQL and MariaDB, [names] on SQLite.

type RawNote struct {
	ID   int64 `orm:"primaryKey;autoIncrement"`
	Body string
}

func (RawNote) TableName() string { return "raw_notes" }

var rawNoteDDL = map[string][]string{
	"sqlite": {`DROP TABLE IF EXISTS raw_notes`,
		`CREATE TABLE raw_notes (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT NOT NULL)`},
	"postgres": {`DROP TABLE IF EXISTS raw_notes`,
		`CREATE TABLE raw_notes (id SERIAL PRIMARY KEY, body TEXT NOT NULL, data JSONB)`},
	"mysql": {`DROP TABLE IF EXISTS raw_notes`,
		"CREATE TABLE raw_notes (id INT AUTO_INCREMENT PRIMARY KEY, body VARCHAR(255) NOT NULL) ENGINE=InnoDB"},
}

func openRawBackend(t *testing.T, b ambientBackend) *orm.DB {
	t.Helper()
	settings, _ := b.settings(t)
	if b.envVar == "" {
		settings = dbconfig.Connection{Driver: "sqlite", Database: filepath.Join(t.TempDir(), "raw.sqlite")}
	}
	db, err := Connect(settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, statement := range rawNoteDDL[b.family] {
		if _, err := db.Exec(context.Background(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	return db
}

type rawCount struct{ N int64 }

type rawText struct{ S string }

func TestIntegrationRawPlaceholders(t *testing.T) {
	for _, b := range ambientBackends {
		t.Run(b.name, func(t *testing.T) {
			db := openRawBackend(t, b)
			ctx := context.Background()

			// Rows whose text holds a ?, inserted beside placeholders and a
			// comment holding another.
			if _, err := db.Exec(ctx, "INSERT INTO raw_notes (body) VALUES (?), ('literal?'), (?) -- not ? here\n",
				"first?", "third"); err != nil {
				t.Fatal(err)
			}

			count := func(query string, args ...any) int64 {
				t.Helper()
				row, err := db.Raw[rawCount](query, args...).First(ctx)
				if err != nil {
					t.Fatalf("%s: %v", query, err)
				}
				return row.N
			}
			text := func(query string, args ...any) string {
				t.Helper()
				row, err := db.Raw[rawText](query, args...).First(ctx)
				if err != nil {
					t.Fatalf("%s: %v", query, err)
				}
				return row.S
			}

			if n := count("SELECT COUNT(*) AS n FROM raw_notes WHERE body = 'literal?' OR body = ?", "third"); n != 2 {
				t.Fatalf("literal and placeholder: %d rows", n)
			}
			if n := count("SELECT COUNT(*) AS n FROM raw_notes /* body = ? */ WHERE body IN (?)",
				orm.InList([]string{"first?", "literal?", "missing"})); n != 2 {
				t.Fatalf("IN list: %d rows", n)
			}
			if n := count("SELECT COUNT(*) AS n FROM raw_notes WHERE body IN (?)", orm.InList([]string{})); n != 0 {
				t.Fatalf("empty IN list: %d rows", n)
			}
			if _, err := db.Raw[rawCount]("SELECT COUNT(*) AS n FROM raw_notes WHERE body NOT IN (?)",
				orm.InList([]string{})).First(ctx); !errors.Is(err, orm.ErrEmptyNotIn) {
				t.Fatalf("empty NOT IN: %v", err)
			}
			if _, err := db.Exec(ctx, "DELETE FROM raw_notes WHERE body = ? AND id = ?", "x"); !errors.Is(err, orm.ErrArgumentCount) {
				t.Fatalf("count: %v", err)
			}

			// A query builder with a hand-written predicate whose literal
			// holds a ?.
			notes, err := db.Model[RawNote]().Where(orm.RawPredicate("(body = 'literal?' OR body = ?)", "first?")).
				OrderBy(orm.RawOrdering("CASE WHEN body = ? THEN 0 ELSE 1 END", "literal?"), orm.Asc("id")).All(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(notes) != 2 || notes[0].Body != "literal?" || notes[1].Body != "first?" {
				t.Fatalf("builder: %+v", notes)
			}

			switch b.family {
			case "postgres":
				if s := text("SELECT $$is it?$$ || ? AS s", "!"); s != "is it?!" {
					t.Fatalf("dollar quote: %q", s)
				}
				if s := text("SELECT $q$ '?' $q$ || E'\\'?' || ? AS s", "."); s != " '?' '?." {
					t.Fatalf("tagged dollar quote and E string: %q", s)
				}
				if s := text(`SELECT body AS "odd?", ? AS s FROM raw_notes LIMIT 1`, "q"); s != "q" {
					t.Fatalf("quoted name: %q", s)
				}
				if n := count("SELECT COUNT(*) AS n FROM raw_notes WHERE id = $1 OR body = $2", 1, "third"); n != 2 {
					t.Fatalf("$n statement: %d rows", n)
				}
				if _, err := db.Exec(ctx, "UPDATE raw_notes SET data = ?::jsonb WHERE body = ?", `{"k": 1, "j": 2}`, "third"); err != nil {
					t.Fatal(err)
				}
				if n := count("SELECT COUNT(*) AS n FROM raw_notes WHERE data ?? 'k' AND id > ?", 0); n != 1 {
					t.Fatalf("jsonb ??: %d rows", n)
				}
				if n := count("SELECT COUNT(*) AS n FROM raw_notes WHERE data ??| ARRAY['x', ?] AND data ??& ARRAY['k','j']", "j"); n != 1 {
					t.Fatalf("jsonb ??| and ??&: %d rows", n)
				}
				if n := count(orm.Verbatim("SELECT COUNT(*) AS n FROM raw_notes WHERE data ? 'k' AND id > $1"), 0); n != 1 {
					t.Fatalf("verbatim: %d rows", n)
				}
				if _, err := db.Raw[rawCount]("SELECT COUNT(*) AS n FROM raw_notes WHERE data ? 'k' AND id > ?", 0).First(ctx); !errors.Is(err, orm.ErrArgumentCount) {
					t.Fatalf("jsonb ? written once: %v", err)
				}
				if _, err := db.Raw[rawCount]("SELECT COUNT(*) AS n FROM raw_notes WHERE id = $1 OR id = ?", 1, 2).First(ctx); !errors.Is(err, orm.ErrMixedPlaceholders) {
					t.Fatalf("mixed: %v", err)
				}
				builder, err := db.Model[RawNote]().Where(orm.RawPredicate("data ?? ?", "k")).All(ctx)
				if err != nil || len(builder) != 1 || builder[0].Body != "third" {
					t.Fatalf("builder jsonb: %+v %v", builder, err)
				}
			case "mysql":
				if s := text(`SELECT CONCAT('it\'s ?', "\"?\"", ?) AS s`, "!"); s != `it's ?"?"!` {
					t.Fatalf("backslash escapes: %q", s)
				}
				if s := text("SELECT `body` AS `s?`, ? AS s FROM raw_notes # a ? comment\nLIMIT 1", "x"); s != "x" {
					t.Fatalf("backticks and # comment: %q", s)
				}
			case "sqlite":
				if s := text("SELECT [body] || ? AS s FROM raw_notes WHERE [id] = ? AND '[?]' <> ''", "!", 1); s != "first?!" {
					t.Fatalf("bracket names: %q", s)
				}
				if s := text("SELECT ?1 || ?1 AS s", "ab"); s != "abab" {
					t.Fatalf("?NNN statement: %q", s)
				}
			}

			// The ambient connection rewrites the same way.
			actx := orm.WithConnection(ctx, db)
			if _, err := orm.Exec(actx, "UPDATE raw_notes SET body = ? WHERE body IN (?) AND body <> 'x?'", "changed",
				orm.InList([]string{"third"})); err != nil {
				t.Fatal(err)
			}
			changed, err := orm.Raw[rawCount]("SELECT COUNT(*) AS n FROM raw_notes WHERE body = ?", "changed").First(actx)
			if err != nil || changed.N != 1 {
				t.Fatalf("ambient: %+v %v", changed, err)
			}
		})
	}
}
