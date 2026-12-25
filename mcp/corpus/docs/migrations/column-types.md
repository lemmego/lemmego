---
title: Column Types Reference
type: docs
prev: docs/migrations/schema-builder
next: docs/migrations/writing-migrations
weight: 82
sidebar:
  open: true
---

## Methods

Every method on `*migration.Table` that declares a column, with the type each
database gets. MySQL's column holds for MariaDB too. The generic name in the first column is the `ColType*` constant,
which you only need when calling `AddColumn` directly.

### Integers

| Method | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| `Increments(name)` | `SERIAL` | `INT UNSIGNED` | `INTEGER` |
| `BigIncrements(name)` | `BIGSERIAL` | `BIGINT UNSIGNED` | `INTEGER` |
| `TinyInt(name)` | `SMALLINT` | `TINYINT` | `TINYINT` |
| `SmallInt(name)` | `SMALLINT` | `SMALLINT` | `SMALLINT` |
| `MediumInt(name)` | `INTEGER` | `MEDIUMINT` | `MEDIUMINT` |
| `Int(name)` | `INTEGER` | `INT` | `INTEGER` |
| `BigInt(name)` | `BIGINT` | `BIGINT` | `BIGINT` |

`UnsignedTinyInt`, `UnsignedSmallInt`, `UnsignedMediumInt`, `UnsignedInt` and
`UnsignedBigInt` are the same types with `Unsigned()` applied — which adds
`UNSIGNED` on MySQL and nothing on PostgreSQL or SQLite.

There is no `Integer` or `BigInteger`. The methods are `Int` and `BigInt`.

### Keys

| Method | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| `ID()` | `id BIGSERIAL … PRIMARY KEY` | `id BIGINT UNSIGNED … PRIMARY KEY AUTO_INCREMENT` | `id INTEGER … PRIMARY KEY AUTOINCREMENT` |
| `ForeignID(name)` | `BIGINT` | `BIGINT UNSIGNED` | `INTEGER` |

`ForeignID` is the referencing column for an `ID()`, with no sequence of its
own; it returns the foreign key to constrain. See
[Foreign keys](/docs/migrations/schema-builder#foreign-keys).

### Decimals

| Method | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| `Float(name, precision, scale)` | `FLOAT` | `FLOAT` | `FLOAT` |
| `Double(name, precision, scale)` | `DOUBLE PRECISION` | `DOUBLE` | `DOUBLE` |
| `Decimal(name, precision, scale)` | `DECIMAL` | `DECIMAL` | `DECIMAL` |

Pass `0, 0` to `Double` unless you mean a precision: `Double(name, 8, 2)`
renders `DOUBLE(8,2)`, which MySQL deprecates and PostgreSQL's
`DOUBLE PRECISION` does not take.

### Text

| Method | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| `Char(name, length)` | `CHAR` | `CHAR` | `CHAR` |
| `String(name, length)` | `VARCHAR` | `VARCHAR` | `VARCHAR` |
| `Text(name)` | `TEXT` | `TEXT` | `TEXT` |
| `Json(name)` | `JSONB` | `JSON` | `TEXT` |
| `UUID(name)` | `UUID` | `CHAR` | `TEXT` |
| `ULID(name)` | `CHAR` | `CHAR` | `TEXT` |

`Json` gives `JSONB` on PostgreSQL rather than `JSON`: it stores a parsed
form, so it is cheaper to read than to write and can carry a GIN index. The
cost is that key order is not preserved and duplicate keys collapse — both
properties of JSON objects rather than of this choice. SQLite has no JSON
type; it stores JSON as `TEXT` and its JSON1 functions operate on `TEXT`, so
that is the answer rather than a fallback.

**MySQL cannot index a JSON column at all**, and no key length helps.
`Validate` says so, pointing at a generated column over the extracted value.
The same check covers `TEXT` and `BLOB` columns, which MySQL refuses in a key
without a length.

### Dates and times

| Method | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| `Date(name)` | `DATE` | `DATE` | `DATE` |
| `Time(name, precision)` | `TIME` | `TIME` | `TIME` |
| `DateTime(name, precision)` | `TIMESTAMP(p)` | `DATETIME(p)` | `DATETIME` |
| `DateTimeTz(name, precision)` | `TIMESTAMP(p) WITH TIME ZONE` | `DATETIME(p)` | `DATETIME` |
| `Timestamp(name, precision)` | `TIMESTAMP(p)` | `TIMESTAMP(p)` | `TIMESTAMP` |
| `TimestampTz(name, precision)` | `TIMESTAMP(p) WITH TIME ZONE` | `TIMESTAMP(p)` | `TIMESTAMP` |

`(p)` is the precision in fractional-second digits, and is left out when it is
`0`. SQLite never gets one: it keeps no precision, and its drivers read a
value back as a `time.Time` only under the bare name.

### Other

| Method | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| `Boolean(name)` | `BOOLEAN` | `BOOLEAN` | `BOOLEAN` |
| `Binary(name)` | `BYTEA` | `BINARY` | `BINARY` |
| `Enum(name, values...)` | `TEXT` + `CHECK` | `ENUM(...)` | `TEXT` + `CHECK` |

`Enum` refuses a value outside its list on every database: the `CHECK` is
`CHECK (name IN (...))`, and MySQL and MariaDB refuse one in strict mode, their
default. Values with a quote in them are escaped.

## Timestamps and soft deletes

```go
t.Timestamps()  // created_at and updated_at, nullable DateTime(name, 6)
t.SoftDeletes() // deleted_at, nullable DateTime("deleted_at", 6)
```

These are the columns the ORM stamps for a model with `CreatedAt`,
`UpdatedAt` and `DeletedAt` fields. For a timestamp with a time zone, or a
database default, declare the column yourself:

```go
t.TimestampTz("created_at", 6).Default(migration.CurrentTimestamp)
```

A soft-delete column must be nullable, and the model field must be
`*time.Time` or `sql.NullTime` — the ORM rejects a bare `time.Time` at
metadata time, because its zero value writes a real timestamp and
`deleted_at IS NULL` would then match nothing and hide the whole table. See
[Soft deletes](/docs/orm/writes#soft-deletes).

## Next steps

- [Writing migrations](/docs/migrations/writing-migrations) — using these
  columns in a migration file.
- [Schema builder](/docs/migrations/schema-builder) — the keys and constraints
  around them.
