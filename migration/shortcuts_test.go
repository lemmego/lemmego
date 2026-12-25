package migration

import (
	"strings"
	"testing"
)

// The DDL each shortcut and fix renders, per dialect. The servers tests apply
// it; these pin the text, so a change to it is a decision rather than a
// surprise.

var allDialects = []string{DriverSQLite, DriverMySQL, DriverPostgres}

func render(dialect string, define func(t *Table)) string {
	return normalizeSchema(CreateFor(dialect, "posts", define).Build())
}

func TestShortcutsDeclareTheConventionalColumns(t *testing.T) {
	want := map[string][]string{
		DriverSQLite: {
			"id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT",
			"created_at DATETIME,", "updated_at DATETIME,", "deleted_at DATETIME",
		},
		DriverMySQL: {
			"id BIGINT UNSIGNED NOT NULL PRIMARY KEY AUTO_INCREMENT",
			"created_at DATETIME(6),", "updated_at DATETIME(6),", "deleted_at DATETIME(6)",
		},
		DriverPostgres: {
			"id BIGSERIAL NOT NULL PRIMARY KEY",
			"created_at TIMESTAMP(6),", "updated_at TIMESTAMP(6),", "deleted_at TIMESTAMP(6)",
		},
	}
	for _, dialect := range allDialects {
		ddl := render(dialect, func(t *Table) {
			t.ID()
			t.Timestamps()
			t.SoftDeletes()
		})
		for _, fragment := range want[dialect] {
			if !strings.Contains(ddl, normalizeSchema(fragment)) {
				t.Errorf("%s: want %q in\n%s", dialect, fragment, ddl)
			}
		}
		if strings.Contains(ddl, normalizeSchema("_at DATETIME NOT NULL")) || strings.Contains(ddl, normalizeSchema("_at TIMESTAMP(6) NOT NULL")) {
			t.Errorf("%s: a timestamp is NOT NULL:\n%s", dialect, ddl)
		}
	}
}

func TestForeignIDIsAPlainKeyColumn(t *testing.T) {
	want := map[string]string{
		DriverSQLite:   "user_id INTEGER NOT NULL",
		DriverMySQL:    "user_id BIGINT UNSIGNED NOT NULL",
		DriverPostgres: "user_id BIGINT NOT NULL",
	}
	for _, dialect := range allDialects {
		ddl := render(dialect, func(t *Table) {
			t.ID()
			t.ForeignID("user_id").Constrained().CascadeOnDelete()
			t.ForeignID("editor_id").Nullable().Constrained("users").NullOnDelete().CascadeOnUpdate()
			t.ForeignID("legacy_id")
		})
		for _, fragment := range []string{
			want[dialect],
			"FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE",
			"FOREIGN KEY (editor_id) REFERENCES users(id) ON DELETE SET NULL ON UPDATE CASCADE",
		} {
			if !strings.Contains(ddl, normalizeSchema(fragment)) {
				t.Errorf("%s: want %q in\n%s", dialect, fragment, ddl)
			}
		}
		if strings.Count(ddl, "SERIAL") > 1 {
			t.Errorf("%s: a foreign id declared a sequence:\n%s", dialect, ddl)
		}
		if strings.Contains(ddl, normalizeSchema("editor_id BIGINT NOT NULL")) || strings.Contains(ddl, normalizeSchema("editor_id INTEGER NOT NULL")) ||
			strings.Contains(ddl, normalizeSchema("editor_id BIGINT UNSIGNED NOT NULL")) {
			t.Errorf("%s: Nullable did not reach the column:\n%s", dialect, ddl)
		}
		if strings.Contains(ddl, normalizeSchema("(legacy_id)")) || strings.Contains(ddl, normalizeSchema("REFERENCES (")) {
			t.Errorf("%s: an unconstrained ForeignID emitted a foreign key:\n%s", dialect, ddl)
		}
		if strings.Contains(ddl, normalizeSchema("CHECK")) {
			t.Errorf("%s: a foreign id carries a CHECK:\n%s", dialect, ddl)
		}
	}
}

func TestForeignKeyMisuseIsRefused(t *testing.T) {
	for _, dialect := range allDialects {
		if err := CreateFor(dialect, "posts", func(t *Table) {
			t.ForeignID("user_id").Constrained().NullOnDelete()
		}).Validate(); err == nil || !strings.Contains(err.Error(), "Nullable") {
			t.Errorf("%s: NullOnDelete on a NOT NULL column = %v; want it refused", dialect, err)
		}
		if err := CreateFor(dialect, "posts", func(t *Table) {
			t.BigInt("user_id")
			t.Foreign("user_id")
		}).Validate(); err == nil || !strings.Contains(err.Error(), "names no table") {
			t.Errorf("%s: Foreign with no table = %v; want it refused", dialect, err)
		}
	}
	if err := recoverError(func() {
		CreateFor(DriverPostgres, "posts", func(t *Table) { t.Foreign("user_id").Nullable() }).Validate()
	}); err == nil {
		t.Error("Nullable on a Foreign key was accepted")
	}
	if err := recoverError(func() {
		CreateFor(DriverPostgres, "posts", func(t *Table) { t.ForeignID("user_id").Constrained("a", "b") }).Validate()
	}); err == nil {
		t.Error("Constrained took two tables")
	}
	// The guess still reads the column: blog_post_id references posts.
	if ddl := render(DriverPostgres, func(t *Table) { t.ForeignID("blog_post_id").Constrained() }); !strings.Contains(ddl, normalizeSchema("REFERENCES posts(id)")) {
		t.Errorf("the referenced table was not guessed from the column:\n%s", ddl)
	}
}

func TestEnumIsConstrainedOnEveryDialect(t *testing.T) {
	want := map[string]string{
		DriverSQLite:   "status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published'))",
		DriverMySQL:    "status ENUM('draft', 'published') NOT NULL DEFAULT 'draft'",
		DriverPostgres: "status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published'))",
	}
	for _, dialect := range allDialects {
		ddl := render(dialect, func(t *Table) { t.Enum("status", "draft", "published").Default("draft") })
		if !strings.Contains(ddl, normalizeSchema(want[dialect])) {
			t.Errorf("%s: want %q in\n%s", dialect, want[dialect], ddl)
		}
	}
	// An Enum added to an existing table is constrained the same way.
	alter := normalizeSchema(AlterFor(DriverSQLite, "posts", func(t *Table) { t.Enum("kind", "a", "b").Nullable() }).Build())
	if !strings.Contains(alter, normalizeSchema("ADD COLUMN kind TEXT CHECK (kind IN ('a', 'b'))")) {
		t.Errorf("sqlite alter: %s", alter)
	}
}

func TestTimeZonedPrecisionOnPostgres(t *testing.T) {
	ddl := render(DriverPostgres, func(t *Table) {
		t.TimestampTz("seen_at", 6)
		t.DateTimeTz("happened_at", 3)
		t.TimestampTz("plain_at", 0)
	})
	for _, fragment := range []string{
		"seen_at TIMESTAMP(6) WITH TIME ZONE NOT NULL",
		"happened_at TIMESTAMP(3) WITH TIME ZONE NOT NULL",
		"plain_at TIMESTAMP WITH TIME ZONE NOT NULL",
	} {
		if !strings.Contains(ddl, normalizeSchema(fragment)) {
			t.Errorf("want %q in\n%s", fragment, ddl)
		}
	}
	if my := render(DriverMySQL, func(t *Table) { t.TimestampTz("seen_at", 6) }); !strings.Contains(my, normalizeSchema("seen_at TIMESTAMP(6) NOT NULL")) {
		t.Errorf("mysql changed: %s", my)
	}
}

func TestDerivedIndexNamesAreShortenedOnlyWhenTooLong(t *testing.T) {
	for _, dialect := range []string{DriverSQLite, DriverPostgres} {
		ddl := normalizeSchema(CreateFor(dialect, "users", func(t *Table) {
			t.ID()
			t.Index("user_id", "position")
		}).Build())
		if !strings.Contains(ddl, normalizeSchema("CREATE INDEX users_user_id_position_index ON users")) {
			t.Errorf("%s: a name that fits changed:\n%s", dialect, ddl)
		}
	}
	long := "long_index_probe_workspace_identifier_lifecycle_status_submitted_at_first_index"
	ddl := normalizeSchema(CreateFor(DriverMySQL, "long_index_probe", func(t *Table) {
		t.ID()
		t.Index("workspace_identifier", "lifecycle_status", "submitted_at_first")
		t.UniqueKey("workspace_identifier", "lifecycle_status", "submitted_at_first", "id")
		t.Index("workspace_identifier", "lifecycle_status", "submitted_at_first").Name(long) // asked for
	}).Build())
	if !strings.Contains(ddl, normalizeSchema("INDEX "+fitIdentifier(long)+" (")) {
		t.Errorf("the long derived index name was not shortened:\n%s", ddl)
	}
	if !strings.Contains(ddl, normalizeSchema("INDEX "+long+" (")) {
		t.Errorf("an explicit name was changed:\n%s", ddl)
	}
	if !strings.Contains(ddl, normalizeSchema("UNIQUE "+fitIdentifier("long_index_probe_workspace_identifier_lifecycle_status_submitted_at_first_id_unique")+" (")) {
		t.Errorf("the long derived unique name was not shortened:\n%s", ddl)
	}
}
