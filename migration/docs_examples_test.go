package migration

import (
	"strings"
	"testing"
)

// Every Go example in content/docs/migrations, compiled and run.
//
// The logging docs in this monorepo were fiction for a whole release — every
// sample called a function that did not exist — because nothing ever ran
// them. The migration docs were no better: they recommended t.Integer, which
// is not a method; t.ForeignID(...).Constrained() for a foreign key column,
// which on PostgreSQL declares a BIGSERIAL; TimestampTz with a precision,
// which emits a syntax error; and `return migration.Drop("users")`, which
// does not compile.
//
// A doc example that is a test cannot drift from the API without this file
// going red. Examples are reproduced here as they appear on the page, in the
// same order; where a page shows a fragment, it is wrapped in the smallest
// thing that compiles.

// --- _index.md -------------------------------------------------------------

// The page's migration. Its CHECK is a PostgreSQL regular expression, so it
// is rendered for PostgreSQL rather than run on SQLite.
func TestDocsIndexExample(t *testing.T) {
	withEmptyMigrator(t)
	mg := Add("20250706000001_create_users_table",
		Create("users", func(t *Table) {
			t.ID()
			t.String("email", 255)
			t.String("handle", 30)
			t.Timestamps()

			t.Check("users_handle_format", `handle ~ '^[a-z0-9][a-z0-9_]{1,29}$'`)
			t.Index("email").Unique().Name("users_email_key")
		}),
		Drop("users"),
	)
	if mg.Version != "20250706000001" {
		t.Fatalf("version %q", mg.Version)
	}
	ddl := CreateFor(DriverPostgres, "users", func(t *Table) {
		t.ID()
		t.String("email", 255)
		t.String("handle", 30)
		t.Timestamps()
		t.Check("users_handle_format", `handle ~ '^[a-z0-9][a-z0-9_]{1,29}$'`)
		t.Index("email").Unique().Name("users_email_key")
	}).Build()
	for _, want := range []string{"id BIGSERIAL NOT NULL PRIMARY KEY", "created_at TIMESTAMP(6)", "CREATE UNIQUE INDEX users_email_key"} {
		if !strings.Contains(ddl, want) {
			t.Errorf("want %q in:\n%s", want, ddl)
		}
	}
}

// --- schema-builder.md -----------------------------------------------------

func TestDocsSchemaBuilderExamples(t *testing.T) {
	// "Why declare instead of writing SQL"
	for _, dialect := range []string{DriverPostgres, DriverMySQL, DriverSQLite} {
		sql := CreateFor(dialect, "circle_members", func(t *Table) {
			t.UnsignedBigInt("circle_id")
			t.UnsignedBigInt("user_id")
			t.String("role", 12).Default("member")
			t.TimestampTz("joined_at", 0).Default(Expr("CURRENT_TIMESTAMP"))
			t.PrimaryKey("circle_id", "user_id")
			t.Index("user_id", "joined_at").Name("circle_members_user_idx")
		}).Build()

		// The table on the page, asserted rather than described.
		if dialect == DriverMySQL {
			if !strings.Contains(sql, "BIGINT UNSIGNED") {
				t.Errorf("MySQL: expected BIGINT UNSIGNED in:\n%s", sql)
			}
			if !strings.Contains(sql, "INDEX circle_members_user_idx") ||
				strings.Contains(sql, "CREATE INDEX") {
				t.Errorf("MySQL: expected an inline index in:\n%s", sql)
			}
		} else {
			if !strings.Contains(sql, "CREATE INDEX circle_members_user_idx") {
				t.Errorf("%s: expected a separate CREATE INDEX in:\n%s", dialect, sql)
			}
		}
		if dialect == DriverPostgres && !strings.Contains(sql, "TIMESTAMP WITH TIME ZONE") {
			t.Errorf("postgres: expected a zoned timestamp in:\n%s", sql)
		}
	}

	// "Create, alter, drop"
	withEmptyMigrator(t)
	Add("20250706000001_create_users_table",
		Create("users", func(t *Table) {
			t.ID()
			t.String("email", 255)
			t.Timestamps()
		}),
		Drop("users"),
	)
	create := CreateFor(DriverPostgres, "users", func(t *Table) {
		t.ID()
		t.String("email", 255)
		t.Timestamps()
	}).Build()
	if !strings.Contains(create, "CREATE TABLE users") {
		t.Errorf("unexpected create:\n%s", create)
	}

	statements := CreateFor(DriverPostgres, "users", func(t *Table) {
		t.ID()
		t.Index("email").Name("users_email_idx")
	}).Statements()
	if len(statements) != 2 {
		t.Errorf("expected a table and an index, got %d statements", len(statements))
	}

	if err := CreateFor(DriverPostgres, "users", func(t *Table) {
		t.ID()
	}).Validate(); err != nil {
		t.Errorf("the Validate example does not validate: %v", err)
	}

	alter := AlterFor(DriverPostgres, "users", func(t *Table) {
		t.Int("view_count").Default(0)
		t.String("nickname", 80).Nullable().Change()
		t.DropColumn("legacy_body")
		t.RenameColumn("body", "body_source")
	}).Build()
	if !strings.Contains(alter, "ALTER TABLE users") {
		t.Errorf("unexpected alter:\n%s", alter)
	}

	if got := DropFor(DriverPostgres, "users").Build(); got != "DROP TABLE users;" {
		t.Errorf("unexpected drop: %q", got)
	}

	// "Columns", and the String-and-Check alternative to Enum.
	columns := CreateFor(DriverPostgres, "posts", func(t *Table) {
		t.ID()
		t.String("email", 255)
		t.Text("bio")
		t.Int("view_count").Default(0)
		t.Boolean("is_published").Default(false)
		t.Json("payload").Nullable()
		t.Enum("state", "draft", "published").Default("draft")
		t.TimestampTz("published_at", 6).Nullable()
		t.Timestamps()
		t.SoftDeletes()

		t.String("status", 16).Default("draft")
		t.Check("posts_status_valid", "status IN ('draft','published','removed')")
	}).Build()
	for _, want := range []string{
		"payload JSONB",
		"published_at TIMESTAMP(6) WITH TIME ZONE,",
		"state TEXT NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'published'))",
		"deleted_at TIMESTAMP(6)",
		"CONSTRAINT posts_status_valid CHECK",
	} {
		if !strings.Contains(normalizeSchema(columns), normalizeSchema(want)) {
			t.Errorf("expected %q in:\n%s", want, columns)
		}
	}

	// "Foreign keys"
	keys := CreateFor(DriverPostgres, "comments", func(t *Table) {
		t.ID()
		t.ForeignID("user_id").Constrained().CascadeOnDelete()
		t.ForeignID("author_id").Constrained("users")
		t.ForeignID("parent_id").Nullable().Constrained("comments").NullOnDelete()
		t.ForeignID("legacy_id").Nullable()
		t.UUID("team_id")
		t.Foreign("team_id").References("id").On("teams").OnDelete("CASCADE")
	}).Build()
	for _, want := range []string{
		"FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE",
		"FOREIGN KEY (author_id) REFERENCES users(id)",
		"parent_id BIGINT,",
		"FOREIGN KEY (parent_id) REFERENCES comments(id) ON DELETE SET NULL",
		"FOREIGN KEY (team_id) REFERENCES teams(id) ON DELETE CASCADE",
	} {
		if !strings.Contains(normalizeSchema(keys), normalizeSchema(want)) {
			t.Errorf("expected %q in:\n%s", want, keys)
		}
	}

	// TimestampTz with a precision renders TIMESTAMP(6) WITH TIME ZONE on
	// Postgres. It used to append the precision after the whole name —
	// TIMESTAMP WITH TIME ZONE(6), a syntax error — and the page warned
	// against it; the warning is gone with the bug.
	precise := CreateFor(DriverPostgres, "posts", func(t *Table) {
		t.TimestampTz("created_at", 6)
	}).Build()
	if !strings.Contains(precise, "TIMESTAMP(6) WITH TIME ZONE") {
		t.Errorf("TimestampTz(name, 6) does not render the precision Postgres "+
			"accepts:\n%s", precise)
	}

	// ForeignID declares a plain BIGINT on Postgres, not the BIGSERIAL with
	// its own sequence the page used to warn about.
	fk := CreateFor(DriverPostgres, "posts", func(t *Table) {
		t.ID()
		t.ForeignID("user_id").Constrained().CascadeOnDelete()
	}).Build()
	if !strings.Contains(fk, "user_id BIGINT NOT NULL") || strings.Contains(fk, "user_id BIGSERIAL") {
		t.Errorf("ForeignID does not declare a plain BIGINT:\n%s", fk)
	}

	// And the Enum split the page describes: a native ENUM on MySQL, a TEXT
	// with a CHECK on Postgres and SQLite.
	//
	// This assertion is here because the first draft of the page said Enum
	// enforced nothing outside MySQL — true once, and fixed since — and this
	// test is what caught it. SQLite's CHECK came in v0.8.
	if pg := CreateFor(DriverPostgres, "posts", func(t *Table) {
		t.Enum("status", "draft", "published")
	}).Build(); !strings.Contains(pg, "CHECK") {
		t.Errorf("postgres no longer gets a CHECK from Enum:\n%s", pg)
	}
	if my := CreateFor(DriverMySQL, "posts", func(t *Table) {
		t.Enum("status", "draft", "published")
	}).Build(); !strings.Contains(my, "ENUM(") {
		t.Errorf("mysql no longer gets a native ENUM:\n%s", my)
	}
	if lite := CreateFor(DriverSQLite, "posts", func(t *Table) {
		t.Enum("status", "draft", "published")
	}).Build(); !strings.Contains(lite, "CHECK (status IN ('draft', 'published'))") {
		t.Errorf("sqlite does not constrain an Enum:\n%s", lite)
	}

	// "Modifiers"
	CreateFor(DriverPostgres, "users", func(t *Table) {
		t.String("email", 255).Unique()
		t.String("name", 255).NotNull()
		t.String("phone", 255).Nullable()
		t.BigIncrements("id").Primary()
		t.Int("views").Unsigned()
	}).Build()

	// "Defaults"
	defaults := CreateFor(DriverPostgres, "users", func(t *Table) {
		t.String("status", 255).Default("active")
		t.String("note", 255).Default("it's fine")
		t.Int("age").Default(18)
		t.Boolean("admin").Default(false)
		t.String("nickname", 255).Nullable().Default(nil)
		t.Int("attempts").Default(Expr("(1 + 1)"))
		t.TimestampTz("created_at", 0).Default(Expr("now()"))
	}).Build()
	for _, want := range []string{"DEFAULT 'active'", "DEFAULT 'it''s fine'", "DEFAULT 18"} {
		if !strings.Contains(defaults, want) {
			t.Errorf("expected %q in:\n%s", want, defaults)
		}
	}

	// CurrentTimestamp on a DATETIME(6), which is the case it exists for.
	CreateFor(DriverMySQL, "users", func(t *Table) {
		t.DateTime("created_at", 6).Default(CurrentTimestamp)
	}).Build()

	// "Keys and constraints"
	CreateFor(DriverPostgres, "circle_members", func(t *Table) {
		t.BigIncrements("id").Primary()
		t.UnsignedBigInt("circle_id")
		t.UnsignedBigInt("user_id")
		t.PrimaryKey("circle_id", "user_id")
	}).Build()

	CreateFor(DriverPostgres, "posts", func(t *Table) {
		t.Int("reaction_count").Default(0)
		t.Int("comment_count").Default(0)
		t.String("kind", 16)
		t.Check("posts_kind_valid", "kind IN ('status','text','link')")
		t.Check("posts_counts_sane", "reaction_count >= 0 AND comment_count >= 0")
	}).Build()

	// "Indexes"
	indexes := CreateFor(DriverPostgres, "posts", func(t *Table) {
		t.UnsignedBigInt("user_id")
		t.String("email", 255)
		t.TimestampTz("created_at", 0)
		t.TimestampTz("deleted_at", 0).Nullable()

		t.Index("user_id")
		t.Index("user_id", "created_at").Name("posts_author_idx")
		t.Index("user_id", "created_at").Desc("created_at").Name("posts_recent_idx")
		t.Index("email").Unique().Name("users_email_key")
		t.Index("email").Unique().Where("deleted_at IS NULL").Name("users_live_email_key")
	}).Build()
	for _, want := range []string{
		"CREATE INDEX posts_recent_idx ON posts (user_id, created_at DESC);",
		"CREATE UNIQUE INDEX users_live_email_key ON posts (email) WHERE deleted_at IS NULL;",
	} {
		if !strings.Contains(normalizeSchema(indexes), normalizeSchema(want)) {
			t.Errorf("expected %q in:\n%s", want, indexes)
		}
	}

	// "Unique: index or constraint" — the page says these differ.
	asIndex := CreateFor(DriverPostgres, "users", func(t *Table) {
		t.String("email", 255)
		t.Index("email").Unique().Name("users_email_key")
	}).Build()
	asConstraint := CreateFor(DriverPostgres, "users", func(t *Table) {
		t.String("email", 255)
		t.UniqueKey("email").Name("users_email_key")
	}).Build()
	if asIndex == asConstraint {
		t.Error("the page says a unique index and a unique key differ; they did not")
	}

	// "Foreign keys"
	fks := CreateFor(DriverPostgres, "endorsements", func(t *Table) {
		t.UnsignedBigInt("user_id")
		t.UnsignedBigInt("skill_id")
		t.Foreign("user_id").References("id").On("users").OnDelete("CASCADE")
		t.Foreign("user_id", "skill_id").
			Name("endorsements_claimed_skill").
			References("user_id", "skill_id").
			On("user_skills").
			OnDelete("CASCADE")
	}).Build()
	if !strings.Contains(normalizeSchema(fks),
		normalizeSchema("CONSTRAINT endorsements_claimed_skill FOREIGN KEY (user_id, skill_id)")) {
		t.Errorf("the named composite key did not render:\n%s", fks)
	}
}

// "Altering a table", which the page gives as one block and whose spellings
// it tabulates per dialect.
func TestDocsAlterExample(t *testing.T) {
	example := func(t *Table) {
		t.Int("view_count").Default(0)
		t.DropIndex("posts_author_idx")
		t.DropUniqueKey("posts_slug_unique")
		t.DropForeignKey("posts_author_fk")
		t.DropCheck("posts_kind_valid").IfExists()
		t.DropPrimaryKey()
	}

	pg := strings.Join(AlterFor(DriverPostgres, "posts", example).Statements(), " ")
	for _, want := range []string{
		"DROP CONSTRAINT posts_pkey",
		"DROP CONSTRAINT posts_slug_unique",
		"DROP CONSTRAINT posts_author_fk",
		"DROP CONSTRAINT IF EXISTS posts_kind_valid",
		"DROP INDEX posts_author_idx;",
	} {
		if !strings.Contains(normalizeSchema(pg), normalizeSchema(want)) {
			t.Errorf("postgres: expected %q in:\n%s", want, pg)
		}
	}

	// The page says a column change is refused on SQLite.
	func() {
		defer func() {
			if recover() == nil {
				t.Error("SQLite accepted a column change, which the page says it refuses")
			}
		}()
		AlterFor(DriverSQLite, "posts", func(t *Table) {
			t.String("slug", 160).Nullable().Change()
		}).Build()
	}()

	// And that MySQL refuses a tolerant drop.
	if err := AlterFor(DriverMySQL, "posts", func(t *Table) {
		t.DropCheck("posts_kind_valid").IfExists()
	}).Validate(); err == nil {
		t.Error("MySQL accepted IF EXISTS, which the page says it refuses")
	}

	// And that MySQL refuses a partial index.
	if err := CreateFor(DriverMySQL, "posts", func(t *Table) {
		t.String("email", 255)
		t.TimestampTz("deleted_at", 0).Nullable()
		t.Index("email").Where("deleted_at IS NULL").Name("posts_live_idx")
	}).Validate(); err == nil {
		t.Error("MySQL accepted a partial index, which the page says it refuses")
	}
}

// --- column-types.md -------------------------------------------------------

func TestDocsColumnTypeTable(t *testing.T) {
	// Every row of every mapping table on the page.
	for _, row := range []struct{ method, postgres, mysql, sqlite string }{
		{"Increments", "SERIAL", "INT UNSIGNED", "INTEGER"},
		{"BigIncrements", "BIGSERIAL", "BIGINT UNSIGNED", "INTEGER"},
		{"ForeignID", "BIGINT", "BIGINT UNSIGNED", "INTEGER"},
		{"TinyInt", "SMALLINT", "TINYINT", "TINYINT"},
		{"SmallInt", "SMALLINT", "SMALLINT", "SMALLINT"},
		{"MediumInt", "INTEGER", "MEDIUMINT", "MEDIUMINT"},
		{"Int", "INTEGER", "INT", "INTEGER"},
		{"BigInt", "BIGINT", "BIGINT", "BIGINT"},
		{"Date", "DATE", "DATE", "DATE"},
		{"Text", "TEXT", "TEXT", "TEXT"},
		{"Json", "JSONB", "JSON", "TEXT"},
		{"UUID", "UUID", "CHAR", "TEXT"},
		{"Boolean", "BOOLEAN", "BOOLEAN", "BOOLEAN"},
		{"Binary", "BYTEA", "BINARY", "BINARY"},
	} {
		t.Run(row.method, func(t *testing.T) {
			for dialect, want := range map[string]string{
				DriverPostgres: row.postgres,
				DriverMySQL:    row.mysql,
				DriverSQLite:   row.sqlite,
			} {
				sql := CreateFor(dialect, "probe", func(tb *Table) {
					declare(tb, row.method, "col")
				}).Build()
				if !strings.Contains(normalizeSchema(sql), normalizeSchema("col "+want)) {
					t.Errorf("%s: %s should give %q, got:\n%s",
						dialect, row.method, want, sql)
				}
			}
		})
	}

	// The dates table, with a precision.
	for _, row := range []struct{ dialect, want string }{
		{DriverPostgres, "a TIMESTAMP(6), b TIMESTAMP(6) WITH TIME ZONE, c TIMESTAMP(6), d TIMESTAMP(6) WITH TIME ZONE"},
		{DriverMySQL, "a DATETIME(6), b DATETIME(6), c TIMESTAMP(6), d TIMESTAMP(6)"},
		{DriverSQLite, "a DATETIME, b DATETIME, c TIMESTAMP, d TIMESTAMP"},
	} {
		ddl := CreateFor(row.dialect, "probe", func(t *Table) {
			t.DateTime("a", 6).Nullable()
			t.DateTimeTz("b", 6).Nullable()
			t.Timestamp("c", 6).Nullable()
			t.TimestampTz("d", 6).Nullable()
		}).Build()
		if !strings.Contains(normalizeSchema(ddl), normalizeSchema(row.want)) {
			t.Errorf("%s: want %q in:\n%s", row.dialect, row.want, ddl)
		}
	}

	// Timestamps and soft deletes, and the zoned column with a default.
	CreateFor(DriverPostgres, "posts", func(t *Table) {
		t.Timestamps()
		t.SoftDeletes()
	}).Build()
	if ddl := CreateFor(DriverPostgres, "posts", func(t *Table) {
		t.TimestampTz("created_at", 6).Default(CurrentTimestamp)
	}).Build(); !strings.Contains(ddl, "TIMESTAMP(6) WITH TIME ZONE NOT NULL DEFAULT") {
		t.Errorf("unexpected: %s", ddl)
	}

	// MySQL refuses a JSON column in a key, with advice of its own.
	err := CreateFor(DriverMySQL, "posts", func(t *Table) {
		t.Json("payload")
		t.Index("payload").Name("posts_payload_idx")
	}).Validate()
	if err == nil || !strings.Contains(err.Error(), "cannot use in an index at all") {
		t.Errorf("MySQL did not refuse a JSON index as the page says: %v", err)
	}
}

func declare(t *Table, method, name string) {
	switch method {
	case "Increments":
		t.Increments(name)
	case "BigIncrements":
		t.BigIncrements(name)
	case "ForeignID":
		t.ForeignID(name)
	case "TinyInt":
		t.TinyInt(name)
	case "SmallInt":
		t.SmallInt(name)
	case "MediumInt":
		t.MediumInt(name)
	case "Int":
		t.Int(name)
	case "BigInt":
		t.BigInt(name)
	case "Date":
		t.Date(name)
	case "Text":
		t.Text(name)
	case "Json":
		t.Json(name)
	case "UUID":
		t.UUID(name)
	case "Boolean":
		t.Boolean(name)
	case "Binary":
		t.Binary(name)
	}
}

// --- writing-migrations.md -------------------------------------------------

// The page's migrations, registered as it shows them and applied up and down
// on SQLite. The raw-SQL example is PostgreSQL's generated column, so it is
// registered and not run.
func TestDocsWritingMigrationsExamples(t *testing.T) {
	db, m := newSQLiteMigrator(t)
	Add("20250706000001_create_users_table",
		Create("users", func(t *Table) {
			t.ID()
			t.String("email", 255)
			t.String("name", 255)
			t.Timestamps()

			t.Index("email").Unique().Name("users_email_key")
		}),
		Drop("users"),
	)
	Add("20250706000002_add_published_at_to_posts",
		Steps(
			Alter("posts", func(t *Table) {
				t.DateTime("published_at", 6).Nullable()
			}),
			SQL(`UPDATE posts SET published_at = created_at`),
		),
		Alter("posts", func(t *Table) {
			t.DropColumn("published_at")
		}),
	)
	// The posts table the second migration alters, so it has one to alter.
	Add("202507060000015_create_posts_table_for_the_example",
		Create("posts", func(t *Table) {
			t.ID()
			t.ForeignID("user_id").Constrained().CascadeOnDelete()
			t.Text("body").Default("")
			t.Timestamps()
			t.SoftDeletes()
		}),
		Steps(
			Drop("post_comments_for_the_example"),
			Drop("posts"),
		),
	)
	_ = docsRawSQLMigration
	_ = docsRememberTokensTable

	if err := Migrate(db, DriverSQLite); err != nil {
		t.Fatalf("the page's migrations do not apply: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO users (email, name, created_at) VALUES ('a@example.com', 'a', CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE post_comments_for_the_example (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if err := m.Down(0); err != nil {
		t.Fatalf("the page's migrations do not roll back: %v", err)
	}
}

func docsRawSQLMigration() *Migration {
	return Add("20250706000003_create_articles_table",
		Steps(
			Create("articles", func(t *Table) {
				t.ID()
				t.ForeignID("user_id").Constrained().CascadeOnDelete()
				t.Text("body").Default("")
				t.SoftDeletes()

				t.Check("articles_body_present", "length(body) > 0")
				t.Index("user_id", "deleted_at").Name("articles_author_idx")
			}),
			SQL(
				`ALTER TABLE articles ADD COLUMN search_vector tsvector
				   GENERATED ALWAYS AS (to_tsvector('english', coalesce(body, ''))) STORED`,
				`CREATE INDEX articles_search_idx ON articles USING GIN (search_vector)`,
			),
		),
		Drop("articles"),
	)
}

// RememberTokensTable's shape, a func of a named string type, as the page
// passes auth.RememberTokensTable to SQLFor.
type docsDialect string

func docsRememberTokensTable(d docsDialect) []string { return nil }

var _ = SQLFor(docsRememberTokensTable)

// The IfExists example from the same page.
func TestDocsDownExample(t *testing.T) {
	got := AlterFor(DriverPostgres, "users", func(t *Table) {
		t.DropCheck("users_handle_not_reserved").IfExists()
	}).Build()
	if !strings.Contains(got, "DROP CONSTRAINT IF EXISTS users_handle_not_reserved") {
		t.Errorf("unexpected: %s", got)
	}
}
