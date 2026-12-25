---
title: Schema Builder
type: docs
prev: docs/migrations/
next: docs/migrations/column-types
weight: 81
sidebar:
  open: true
---

## What the builder gives you

`migration.SQL` with hand-written SQL always works. The reason to declare a
table instead is that the same declaration comes out differently on each
database, and hand-written SQL is correct for exactly one of them.

One table, built for each (MySQL's column covers MariaDB too):

```go
migration.CreateFor(migration.DriverPostgres, "circle_members", func(t *migration.Table) {
    t.UnsignedBigInt("circle_id")
    t.UnsignedBigInt("user_id")
    t.String("role", 12).Default("member")
    t.TimestampTz("joined_at", 0).Default(migration.Expr("CURRENT_TIMESTAMP"))
    t.PrimaryKey("circle_id", "user_id")
    t.Index("user_id", "joined_at").Name("circle_members_user_idx")
})
```

| | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| `UnsignedBigInt` | `BIGINT` | `BIGINT UNSIGNED` | `BIGINT` |
| `TimestampTz` | `TIMESTAMP WITH TIME ZONE` | `TIMESTAMP` | `TIMESTAMP` |
| `Index` | a separate `CREATE INDEX` | an inline `INDEX` clause | a separate `CREATE INDEX` |
| `ForeignID` | `BIGINT` | `BIGINT UNSIGNED` | `INTEGER` |

MySQL takes its index inside the table and its unsigned integers in the type.
Neither is something SQL written for PostgreSQL would get right.

## Create, alter, drop

`Create`, `Alter` and `Drop` return a `*Schema`, which is a migration
[step](/docs/migrations/writing-migrations#steps): pass it to `migration.Add`
and it is rendered and executed when the migration runs.

```go
var _ = migration.Add("20250706000001_create_users_table",
    migration.Create("users", func(t *migration.Table) {
        t.ID()
        t.String("email", 255)
        t.Timestamps()
    }),
    migration.Drop("users"),
)
```

The table callback runs when the schema is rendered — not when the file is
loaded — for the database being migrated: inside a migration run, the
migrator's dialect, and outside one, `DB_DRIVER`. So one registered migration
applied to a SQLite test database and then to Postgres gets each its own DDL.

To render the DDL yourself, `Build` returns the whole statement,
newline-joined when there is more than one — a table plus the `CREATE INDEX`
lines that follow it. `Statements` returns them separately, which a driver
that will not take several at once needs:

```go
for _, statement := range migration.Create("users", func(t *migration.Table) {
    t.ID()
    t.Index("email").Name("users_email_idx")
}).Statements() {
    if _, err := tx.Exec(statement); err != nil {
        return err
    }
}
```

`Build` panics on a schema that cannot be rendered. `Validate` returns the
same error if you would rather check, and a schema passed to `Add` returns it
as the migration's error:

```go
if err := migration.Create("users", func(t *migration.Table) {
    t.ID()
}).Validate(); err != nil {
    return err
}
```

Altering and dropping:

```go
alter := migration.Alter("users", func(t *migration.Table) {
    t.Int("view_count").Default(0)
    t.String("nickname", 80).Nullable().Change()
    t.DropColumn("legacy_body")
    t.RenameColumn("body", "body_source")
})

drop := migration.Drop("users") // DROP TABLE users
```

`CreateFor`, `AlterFor` and `DropFor` take a dialect instead, which is how you
render DDL for a database you are not connected to — and how these examples
are tested. A step that needs the dialect itself is
`migration.SQLFor(func(dialect string) []string { … })`, or reads
`migration.GetMigrator().Dialect()` inside a `migration.Func`.

## Columns

```go
t.ID()
t.String("email", 255)
t.Text("bio")
t.Int("view_count").Default(0)
t.Boolean("is_published").Default(false)
t.Json("payload").Nullable()
t.Enum("status", "draft", "published").Default("draft")
t.TimestampTz("published_at", 6).Nullable()
t.Timestamps()
t.SoftDeletes()
```

The full list is in [Column Types](/docs/migrations/column-types).

### Shortcuts

| Shortcut | Declares |
|---|---|
| `t.ID()` | `BigIncrements("id").Primary()` — the auto-incrementing key a `ForeignID` references |
| `t.Timestamps()` | nullable `created_at` and `updated_at`, `DateTime(name, 6)` — what the ORM stamps on insert and update |
| `t.SoftDeletes()` | nullable `deleted_at`, `DateTime("deleted_at", 6)` — what a model's `DeletedAt *time.Time` maps to |
| `t.ForeignID("user_id")` | the column a foreign key to an `ID()` needs; see [Foreign keys](#foreign-keys) |

`DateTime(name, 6)` is `DATETIME(6)` on MySQL and MariaDB, `TIMESTAMP(6)` on
PostgreSQL and `DATETIME` on SQLite, which keeps no precision and whose
drivers read a value back as a time only under that bare name.

`Enum` is constrained on every database: a native `ENUM` on MySQL and MariaDB,
and a `TEXT` column with `CHECK (status IN (...))` on PostgreSQL and SQLite.
A value outside the list is refused, and `NULL` is allowed only on a
`Nullable()` one. For a set of values that will grow, a `String` and a named
`Check` is easier to change later, because the check can be dropped by name:

```go
t.String("status", 16).Default("draft")
t.Check("posts_status_valid", "status IN ('draft','published','removed')")
```

### Modifiers

```go
t.String("email", 255).Unique()
t.String("name", 255).NotNull()
t.String("phone", 255).Nullable()
t.BigIncrements("id").Primary()
t.Int("views").Unsigned()
t.String("nickname", 80).Nullable().Change()   // in an Alter
```

`Unsigned()` on PostgreSQL emits nothing, and never has: suffixes are decided
before the column is marked. MySQL honours it, because its `UNSIGNED` is read
when the type is rendered.

### Defaults

`Default` takes a value and renders it as the right SQL literal for its Go
type — strings quoted and escaped, numbers and booleans bare, `nil` as
`DEFAULT NULL`:

```go
t.String("status", 255).Default("active")      // DEFAULT 'active'
t.String("note", 255).Default("it's fine")     // DEFAULT 'it''s fine'
t.Int("age").Default(18)                       // DEFAULT 18
t.Boolean("admin").Default(false)              // DEFAULT FALSE on PostgreSQL, 0 elsewhere
t.String("nickname", 255).Nullable().Default(nil)
```

For an *expression* rather than a value, wrap it in `migration.Expr`, which is
emitted verbatim:

```go
t.Int("attempts").Default(migration.Expr("(1 + 1)"))
t.TimestampTz("created_at", 0).Default(migration.Expr("now()"))
```

Insert-time timestamps have their own value, because MySQL requires the
default's fractional-second precision to match the column's —
`CurrentTimestamp` handles that, where a hand-written
`Expr("CURRENT_TIMESTAMP")` is rejected on a `DATETIME(6)` column:

```go
t.DateTime("created_at", 6).Default(migration.CurrentTimestamp)
```

A value of a type with no SQL literal form is reported by `Validate`, and
panics in `Build`, naming the table and column rather than being dropped in
silence.

## Keys and constraints

### Primary keys

```go
t.ID()                                 // BigIncrements("id").Primary()
t.PrimaryKey("circle_id", "user_id")   // composite
```

On MySQL an auto-increment column must be a key; if you do not mark one, the
builder marks it rather than emitting DDL the server would refuse.

### Checks

`CHECK` is standard SQL — PostgreSQL, MySQL 8.0.16+ and SQLite all enforce
one. Name it, because the name is what an error reports and what a later
migration drops:

```go
t.Check("posts_kind_valid", "kind IN ('status','text','link')")
t.Check("posts_counts_sane", "reaction_count >= 0 AND comment_count >= 0")
```

### Indexes

```go
t.Index("user_id")
t.Index("user_id", "created_at").Name("posts_author_idx")
t.Index("user_id", "created_at").Desc("created_at").Name("posts_recent_idx")
t.Index("email").Unique().Name("users_email_key")
t.Index("email").Unique().Where("deleted_at IS NULL").Name("users_live_email_key")
```

Without `Name`, an index is named `<table>_<columns>_index` and a unique key
`<table>_<columns>_unique` — always with the table, because an index name is
schema-wide on PostgreSQL and SQLite, and two tables each wanting
`(user_id, position)` would otherwise collide and fail the run. A derived name
longer than 63 bytes — PostgreSQL's limit, which it truncates to silently, and
one under MySQL's 64, past which it refuses the name — is cut to 54 and given
eight hex digits of its hash, so two long names never become one. A name that
fits is never changed, and a name you set with `Name` is used as written.

`Name` matters more than it looks. The derived name is right for a new table
and wrong for one that exists: every index in a migration that has already run
has a name in somebody's database, and a builder that cannot reproduce it
forces the whole statement to be hand-written.

`Desc` names a column already in the index. Writing the direction into the
column list — `Index("created_at DESC")` — happens to work today only because
the builder joins its arguments verbatim, and stops working the moment it
quotes an identifier. A column named in `Desc` that the index does not carry
is an error from `Validate`.

`Where` makes it partial. **MySQL has no partial index in any form**, so
`Validate` refuses one there rather than dropping the predicate — an index
silently covering every row instead of a tenth gives correct results and a
query plan nobody can account for.

### Unique: index or constraint

These are different objects, and on PostgreSQL the difference is visible:

```go
t.Index("email").Unique().Name("users_email_key")   // CREATE UNIQUE INDEX
t.UniqueKey("email").Name("users_email_key")        // CONSTRAINT ... UNIQUE
```

`pg_dump` renders the constraint as `ALTER TABLE … ADD CONSTRAINT` and the
index as `CREATE UNIQUE INDEX`, so a schema being *matched* rather than merely
created has to produce the right one. MySQL implements the constraint with an
index, which is what makes the distinction easy to lose.

Reach for `UniqueKey` when the uniqueness is part of what the table is, and
for `Index(...).Unique()` when it is a lookup index that happens to be unique
— or one you will want a `Where` on.

### Foreign keys

`ForeignID` declares a column holding another table's id, and returns its
foreign key:

```go
t.ForeignID("user_id").Constrained().CascadeOnDelete()                    // REFERENCES users(id)
t.ForeignID("author_id").Constrained("users")                             // a table of your choosing
t.ForeignID("parent_id").Nullable().Constrained("comments").NullOnDelete()
t.ForeignID("legacy_id").Nullable()                                       // a column, no constraint
```

The column has the type `ID()` declares, without its sequence: `BIGINT
UNSIGNED` on MySQL and MariaDB — which a foreign key there must match exactly
— `BIGINT` on PostgreSQL and `INTEGER` on SQLite. It is `NOT NULL` unless
`Nullable()` comes before `Constrained`. `Constrained()` with no table guesses
it from the column: `user_id` references `users`, `blog_post_id` references
`posts`.

| On the referenced row's… | Method | SQL |
|---|---|---|
| delete | `CascadeOnDelete()` | `ON DELETE CASCADE` |
| delete | `NullOnDelete()` | `ON DELETE SET NULL` — the column must be `Nullable()`, which `Validate` checks |
| delete | `RestrictOnDelete()` | `ON DELETE RESTRICT` |
| key change | `CascadeOnUpdate()` | `ON UPDATE CASCADE` |
| either | `OnDelete(sql)`, `OnUpdate(sql)` | as written |

For a key that is not an `ID()` — a UUID, a composite — declare the columns
and the key separately:

```go
t.UUID("team_id")
t.Foreign("team_id").References("id").On("teams").OnDelete("CASCADE")

t.Foreign("user_id", "skill_id").
    Name("endorsements_claimed_skill").
    References("user_id", "skill_id").
    On("user_skills").
    OnDelete("CASCADE")
```

`References` takes a column list, so a composite key is one constraint over
the pair. Two single-column keys are not the same thing: neither of them
refuses a row naming a user and a skill that are never paired, which is the
invariant a pivot exists to hold. `Validate` refuses a key referencing a
different number of columns than it carries, and a `Foreign` with no table.

`Name` is opt-in. Without it the key is anonymous and the database derives a
name of its own. Set it when you need a stable name to reference later — to
drop the constraint by name in a later migration, or to match a name that
already exists.

SQLite cannot add a constraint to a table that exists, so a `ForeignID` with
`Constrained` belongs in the `Create` of its table there; in an `Alter` on
SQLite the builder refuses it.

## Altering a table

```go
migration.Alter("posts", func(t *migration.Table) {
    t.Int("view_count").Default(0)
    t.String("slug", 160).Nullable().Change()
    t.DropColumn("legacy_body")
    t.RenameColumn("body", "body_source")

    t.DropIndex("posts_author_idx")
    t.DropUniqueKey("posts_slug_unique")
    t.DropForeignKey("posts_author_fk")
    t.DropCheck("posts_kind_valid").IfExists()
    t.DropPrimaryKey()
})
```

The three dialects disagree more here than anywhere else:

| | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| drop a primary key | `DROP CONSTRAINT <table>_pkey` | `DROP PRIMARY KEY` | refused |
| drop a unique key | `DROP CONSTRAINT <name>` | `DROP INDEX <name>` | refused |
| drop a foreign key | `DROP CONSTRAINT <name>` | `DROP FOREIGN KEY <name>` | refused |
| drop an index | `DROP INDEX <name>`, its own statement | `ALTER TABLE … DROP INDEX` | `DROP INDEX <name>` |
| change a column | `ALTER COLUMN … TYPE`, plus `SET`/`DROP NOT NULL` | `MODIFY COLUMN …` | refused |
| several actions | one statement, comma-separated | one statement, comma-separated | **one statement each** |

`DropPrimaryKey()` takes no argument — PostgreSQL needs the name and derives
`<table>_pkey`, MySQL does not use one.

`IfExists` is for a down migration, which should not fail because the thing it
removes is already gone. **MySQL has no `IF EXISTS`** on any of these — not on
an `ALTER TABLE` drop action and not on `DROP INDEX` — so `Validate` refuses
it there rather than quietly dropping the tolerance.

SQLite's `ALTER TABLE` does `RENAME TO`, `RENAME COLUMN`, `ADD COLUMN` and
`DROP COLUMN`, and nothing else. Changing a column or a constraint there means
rebuilding the table, which is a migration you write yourself — so the builder
refuses rather than emitting something SQLite will reject.

## What still needs raw SQL

`migration.SQL` is the sanctioned escape hatch. These have no portable form
and are not pretending to:

- **Expression and operator-class indexes**, `tsvector`, `GIN`/`GiST` —
  PostgreSQL only.
- **Functions and triggers.** `plpgsql` is PostgreSQL, MySQL's trigger syntax
  differs, and SQLite has no stored functions at all.
- **Generated columns**, whose expression is dialect-specific.
- **`COMMENT ON`.** PostgreSQL and MySQL spell it differently; SQLite has none.
- **Altering a column or a constraint on SQLite**, as above.

```go
// A generated column and the GIN index over it: PostgreSQL, and only
// PostgreSQL, so there is nothing for the builder to render per database.
migration.SQL(
    `ALTER TABLE posts ADD COLUMN search_vector tsvector
       GENERATED ALWAYS AS (to_tsvector('english', coalesce(body, ''))) STORED`,
    `CREATE INDEX posts_search_idx ON posts USING GIN (search_vector)`,
)
```

When the SQL differs per database rather than existing on only one,
`migration.SQLFor` picks it when the migration runs; see
[Steps](/docs/migrations/writing-migrations#steps).

## Next steps

- [Column types reference](/docs/migrations/column-types) — every column method
  in one table.
- [Writing migrations](/docs/migrations/writing-migrations) — putting the
  builder into a versioned file.
- [Raw SQL & DDL](/docs/database/raw-sql-and-ddl) — for what the builder cannot
  express.
