package migration

import (
	"strings"
	"testing"
)

// The fixes below were each found wrong on at least one of the four servers
// by applying the DDL, which is the only test of DDL worth trusting: every
// one of them read correctly.

// ForeignID declared its column with BigIncrements' type, a BIGSERIAL on
// Postgres: a column with its own sequence and a nextval() default, so a row
// inserted without user_id took the sequence's next number — which, the
// referenced table having a row 1, satisfied the foreign key. And a ForeignID
// that was never constrained was still rendered as a foreign key, REFERENCES
// (id) with no table, which every server refuses.
func TestForeignIDOnEveryServer(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		Add("20260301000001_create_fk_authors",
			Create("fk_authors", func(t *Table) {
				t.ID()
				t.String("name", 64)
			}),
			Drop("fk_authors"))
		Add("20260301000002_create_fk_posts",
			Create("fk_posts", func(t *Table) {
				t.ID()
				t.ForeignID("fk_author_id").Constrained("fk_authors").CascadeOnDelete()
				t.ForeignID("editor_id").Nullable().Constrained("fk_authors").NullOnDelete()
				// Only a column: nothing references anything.
				t.ForeignID("legacy_id").Nullable()
				t.String("title", 64)
			}),
			Drop("fk_posts"))
		s.up(t)

		if err := s.exec(`INSERT INTO fk_authors (name) VALUES (?)`, "ada"); err != nil {
			t.Fatal(err)
		}
		if err := s.exec(`INSERT INTO fk_authors (name) VALUES (?)`, "grace"); err != nil {
			t.Fatal(err)
		}
		if err := s.exec(`INSERT INTO fk_posts (title) VALUES (?)`, "no author"); err == nil {
			t.Error("a post with no fk_author_id was stored: the column has a default of its own")
		}
		if err := s.exec(`INSERT INTO fk_posts (fk_author_id, editor_id, legacy_id, title) VALUES (?, ?, ?, ?)`, 1, 2, 999, "first"); err != nil {
			t.Fatalf("a post referencing author 1, edited by 2, was refused: %v", err)
		}
		if err := s.exec(`INSERT INTO fk_posts (fk_author_id, title) VALUES (?, ?)`, 42, "dangling"); err == nil {
			t.Error("a post referencing no author was stored: the foreign key is missing")
		}
		if s.name == "postgres" {
			var sequences int
			if err := s.db.QueryRow(`SELECT COUNT(*) FROM pg_class WHERE relkind = 'S' AND relname LIKE 'fk_posts_%_id_seq' AND relname <> 'fk_posts_id_seq'`).Scan(&sequences); err != nil {
				t.Fatal(err)
			}
			if sequences != 0 {
				t.Errorf("Postgres holds %d sequences for fk_posts' foreign id columns; want none", sequences)
			}
		}

		// NullOnDelete: deleting the editor empties editor_id.
		if err := s.exec(`DELETE FROM fk_authors WHERE id = ?`, 2); err != nil {
			t.Fatal(err)
		}
		var editor *int64
		if err := s.db.QueryRow(`SELECT editor_id FROM fk_posts WHERE title = 'first'`).Scan(&editor); err != nil {
			t.Fatal(err)
		}
		if editor != nil {
			t.Errorf("editor_id = %d after its author was deleted; want NULL", *editor)
		}
		// CascadeOnDelete: deleting the author deletes the post.
		if err := s.exec(`DELETE FROM fk_authors WHERE id = ?`, 1); err != nil {
			t.Fatal(err)
		}
		var posts int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM fk_posts`).Scan(&posts); err != nil {
			t.Fatal(err)
		}
		if posts != 0 {
			t.Errorf("%d posts survived their author's deletion; want 0", posts)
		}

		s.down(t)
		if s.tableExists(t, "fk_posts") || s.tableExists(t, "fk_authors") {
			t.Error("rolling back left a table behind")
		}
		s.up(t) // and it applies again
	})
}

// Enum gave SQLite a TEXT column and nothing else, so it held any string.
// Postgres has had its CHECK and MySQL and MariaDB their native ENUM; all four
// must refuse a value outside the list.
func TestEnumOnEveryServer(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		Add("20260302000001_create_enum_posts",
			Create("enum_posts", func(t *Table) {
				t.ID()
				t.Enum("state", "draft", "published").Default("draft")
				t.Enum("kind", "post", "page").Nullable()
			}),
			Drop("enum_posts"))
		s.up(t)

		if err := s.exec(`INSERT INTO enum_posts (state, kind) VALUES (?, ?)`, "published", "page"); err != nil {
			t.Fatalf("a permitted row was refused: %v", err)
		}
		if err := s.exec(`INSERT INTO enum_posts (kind) VALUES (?)`, nil); err != nil {
			t.Fatalf("the default and a NULL were refused: %v", err)
		}
		if err := s.exec(`INSERT INTO enum_posts (state) VALUES (?)`, "nonsense"); err == nil {
			t.Errorf("%s stored a state outside the Enum's values", s.name)
		}
		if err := s.exec(`INSERT INTO enum_posts (state, kind) VALUES (?, ?)`, "draft", "nonsense"); err == nil {
			t.Errorf("%s stored a nullable Enum's value outside its list", s.name)
		}
		s.down(t)
	})
}

// TimestampTz and DateTimeTz with a precision rendered
// TIMESTAMP WITH TIME ZONE(6) on Postgres, a syntax error.
func TestTimeZonedPrecisionOnEveryServer(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		Add("20260303000001_create_tz_events",
			Create("tz_events", func(t *Table) {
				t.ID()
				t.TimestampTz("seen_at", 6).Nullable()
				t.DateTimeTz("happened_at", 3).Nullable()
				t.TimestampTz("recorded_at", 6).Default(CurrentTimestamp)
			}),
			Drop("tz_events"))
		s.up(t)
		if s.name == "postgres" {
			var precision int
			if err := s.db.QueryRow(`SELECT datetime_precision FROM information_schema.columns WHERE table_name = 'tz_events' AND column_name = 'happened_at'`).Scan(&precision); err != nil {
				t.Fatal(err)
			}
			if precision != 3 {
				t.Errorf("happened_at has precision %d; want 3", precision)
			}
		}
		s.down(t)
	})
}

// A derived index name over 63 bytes was truncated by Postgres, so two
// indexes whose names shared their first 63 bytes became one name and the
// second CREATE INDEX failed the batch; MySQL and MariaDB refused the name
// outright. Two tables with the same multi-column index — the collision the
// table prefix fixed before v0.8 — are kept here as well.
func TestDerivedIndexNamesOnEveryServer(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		Add("20260304000001_create_long_index_probe",
			Create("long_index_probe", func(t *Table) {
				t.ID()
				t.BigInt("workspace_identifier")
				t.String("lifecycle_status", 32)
				t.BigInt("submitted_at_first")
				t.BigInt("submitted_at_second")
				t.Index("workspace_identifier", "lifecycle_status", "submitted_at_first")
				t.Index("workspace_identifier", "lifecycle_status", "submitted_at_second")
				t.UniqueKey("workspace_identifier", "lifecycle_status", "submitted_at_first", "id")
			}),
			Drop("long_index_probe"))
		for _, table := range []string{"pair_probe_a", "pair_probe_b"} {
			Add("2026030400000"+map[string]string{"pair_probe_a": "2", "pair_probe_b": "3"}[table]+"_create_"+table,
				Create(table, func(t *Table) {
					t.ID()
					t.BigInt("user_id")
					t.Int("position")
					t.Index("user_id", "position")
				}),
				Drop(table))
		}
		s.up(t)
		if err := s.exec(`INSERT INTO long_index_probe (workspace_identifier, lifecycle_status, submitted_at_first, submitted_at_second) VALUES (?, ?, ?, ?)`, 1, "open", 2, 3); err != nil {
			t.Fatal(err)
		}
		s.down(t)
		s.up(t)
	})
}

func TestDerivedNamesFitEveryServer(t *testing.T) {
	short := "users_user_id_position_index"
	if got := fitIdentifier(short); got != short {
		t.Fatalf("a name that fits was changed: %q", got)
	}
	long := "long_index_probe_workspace_identifier_lifecycle_status_submitted_at_first_index"
	other := strings.Replace(long, "first", "second", 1)
	a, b := fitIdentifier(long), fitIdentifier(other)
	if len(a) > 63 || len(b) > 63 {
		t.Fatalf("shortened names are %d and %d bytes; want at most 63", len(a), len(b))
	}
	if a == b {
		t.Fatalf("two long names sharing a prefix shortened to the same %q", a)
	}
	if !strings.HasPrefix(a, long[:54]) || a != fitIdentifier(long) {
		t.Fatalf("shortening is not a stable cut of the name: %q", a)
	}
}
