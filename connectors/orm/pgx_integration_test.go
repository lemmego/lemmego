package ormconnector

// What lemmego's Postgres driver, pgx, hands back and reports through the ORM
// on a real server. Set ORM_POSTGRES_DSN.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"lemmego.org/db/dbconfig"
	"lemmego.org/orm"
)

func openPostgres(t *testing.T) *orm.DB {
	t.Helper()
	dsn := os.Getenv("ORM_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set ORM_POSTGRES_DSN to run the Postgres driver tests")
	}
	db, err := Connect(dbconfig.Connection{Driver: "postgres", URL: dsn, MaxOpenConns: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func mustExec(t *testing.T, db *orm.DB, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := db.Exec(context.Background(), statement); err != nil {
			t.Fatalf("%v\nSQL: %s", err, statement)
		}
	}
}

type PgxTypeRow struct {
	ID     int64 `orm:"primaryKey;autoIncrement"`
	Doc    json.RawMessage
	Meta   string
	Amount string
	Ratio  float64
	At     time.Time
	Naive  time.Time
	Day    time.Time
	Clock  time.Time
	Zoned  time.Time
	Blob   []byte
	Note   *string
	Tags   string
	Ident  string
	Flag   bool
}

func (PgxTypeRow) TableName() string { return "orm_pgx_types" }

// Every type a model commonly maps round-trips through the ORM unchanged.
func TestIntegrationPgxRoundTripsTheTypesModelsUse(t *testing.T) {
	db := openPostgres(t)
	ctx := context.Background()
	mustExec(t, db, `DROP TABLE IF EXISTS orm_pgx_types`, `CREATE TABLE orm_pgx_types (
		id BIGSERIAL PRIMARY KEY, doc JSONB NOT NULL, meta JSON NOT NULL, amount NUMERIC(12,3) NOT NULL,
		ratio NUMERIC(6,4) NOT NULL, at TIMESTAMPTZ NOT NULL, naive TIMESTAMP NOT NULL, day DATE NOT NULL,
		clock TIME NOT NULL, zoned TIMETZ NOT NULL, blob BYTEA NOT NULL, note TEXT, tags TEXT[] NOT NULL,
		ident UUID NOT NULL, flag BOOLEAN NOT NULL)`)
	t.Cleanup(func() { _, _ = db.SQLDB().Exec(`DROP TABLE IF EXISTS orm_pgx_types`) })

	at := time.Date(2026, 3, 4, 5, 6, 7, 123456000, time.FixedZone("+05:30", 5*3600+1800))
	naive := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	blob := []byte{0, 1, 2, 0xfe, 0xff, 0}
	row := &PgxTypeRow{
		Doc: json.RawMessage(`{"b": [1, 2], "a": "x"}`), Meta: `{"z":1,"a":2}`, Amount: "12.345", Ratio: 0.5,
		At: at, Naive: naive, Day: time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC),
		Clock: time.Date(0, 1, 1, 13, 14, 15, 0, time.UTC), Zoned: time.Date(0, 1, 1, 13, 14, 15, 0, time.UTC),
		Blob: blob, Tags: "{a,b}", Ident: "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", Flag: true,
	}
	if _, err := db.Model[PgxTypeRow]().Create(ctx, row); err != nil {
		t.Fatal(err)
	}
	if row.ID == 0 {
		t.Fatal("RETURNING did not write the key back")
	}
	got, err := db.Model[PgxTypeRow]().Find(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	// jsonb is the server's normal form; json keeps the text as written.
	if string(got.Doc) != `{"a": "x", "b": [1, 2]}` || got.Meta != `{"z":1,"a":2}` {
		t.Errorf("JSON read back as %s and %s", got.Doc, got.Meta)
	}
	if got.Amount != "12.345" || got.Ratio != 0.5 {
		t.Errorf("numeric read back as %q and %v", got.Amount, got.Ratio)
	}
	// TIMESTAMPTZ is an instant; pgx hands it over in the process's zone.
	if !got.At.Equal(at) || got.At.Location() != time.Local {
		t.Errorf("timestamptz read back as %v (%v), want the instant %v in time.Local", got.At, got.At.Location(), at)
	}
	// TIMESTAMP has no zone: its wall clock comes back, as UTC.
	if !got.Naive.Equal(naive) || got.Naive.Location() != time.UTC {
		t.Errorf("timestamp read back as %v", got.Naive)
	}
	if got.Day.Format(time.DateOnly) != "2026-03-04" || got.Clock.Format(time.TimeOnly) != "13:14:15" {
		t.Errorf("date and time read back as %v and %v", got.Day, got.Clock)
	}
	if !bytes.Equal(got.Blob, blob) || got.Note != nil || got.Tags != "{a,b}" || got.Ident != row.Ident || !got.Flag {
		t.Errorf("read back %+v", got)
	}
	note := "set"
	got.Note = &note
	if _, err := db.Model[PgxTypeRow]().Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	again, err := db.Model[PgxTypeRow]().Find(ctx, row.ID)
	if err != nil || again.Note == nil || *again.Note != "set" {
		t.Fatalf("a NULL column set: %v, %v", again, err)
	}
}

// What a column scanned into any arrives as. These are pgx's choices, and
// what the upgrade notes describe: lib/pq handed over []byte for numeric,
// uuid, arrays and intervals, where pgx hands over a string, and a time.Time
// for TIME, where pgx hands over its text.
func TestIntegrationPgxScansIntoAny(t *testing.T) {
	db := openPostgres(t)
	for expression, want := range map[string]any{
		`1::int4`:         int64(1),
		`2::int8`:         int64(2),
		`1.5::float8`:     1.5,
		`12.340::numeric`: "12.340",
		`true`:            true,
		`'txt'::text`:     "txt",
		`'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11'::uuid`: "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11",
		`ARRAY[1,2]::int4[]`:                           "{1,2}",
		`'1 day 02:00:00'::interval`:                   "1 day 02:00:00",
		`'03:04:05'::time`:                             "03:04:05",
		`NULL::text`:                                   nil,
	} {
		var got any
		if err := db.SQLDB().QueryRow(`SELECT ` + expression).Scan(&got); err != nil {
			t.Fatalf("%s: %v", expression, err)
		}
		if got != want {
			t.Errorf("%s scanned into any as %T %v, want %T %v", expression, got, got, want, want)
		}
	}
	// bytea, json and jsonb arrive as []byte.
	for expression, want := range map[string][]byte{
		`'\xdead'::bytea`:   {0xde, 0xad},
		`'{"a": 1}'::jsonb`: []byte(`{"a": 1}`),
		`'{"a":1}'::json`:   []byte(`{"a":1}`),
	} {
		var got any
		if err := db.SQLDB().QueryRow(`SELECT ` + expression).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if b, ok := got.([]byte); !ok || !bytes.Equal(b, want) {
			t.Errorf("%s scanned into any as %T %v", expression, got, got)
		}
	}
	var stamp any
	if err := db.SQLDB().QueryRow(`SELECT '2026-01-02 03:04:05+00'::timestamptz`).Scan(&stamp); err != nil {
		t.Fatal(err)
	}
	if at, ok := stamp.(time.Time); !ok || at.Location() != time.Local || !at.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Errorf("timestamptz scanned into any as %T %v", stamp, stamp)
	}
}

// pgx binds an argument by the parameter's type, so slices bind as arrays
// and maps as JSON — and a number for a text parameter is refused rather
// than sent as its spelling, as lib/pq sent it.
func TestIntegrationPgxBindsArgumentsByType(t *testing.T) {
	db := openPostgres(t)
	var tags string
	if err := db.SQLDB().QueryRow(`SELECT $1::text[]::text`, []string{"a", "b c"}).Scan(&tags); err != nil || tags != `{a,"b c"}` {
		t.Errorf("[]string bound as %q, %v", tags, err)
	}
	var doc string
	if err := db.SQLDB().QueryRow(`SELECT $1::jsonb::text`, map[string]any{"a": 1}).Scan(&doc); err != nil || doc != `{"a": 1}` {
		t.Errorf("map bound as %q, %v", doc, err)
	}
	var text string
	err := db.SQLDB().QueryRow(`SELECT $1::text`, 5).Scan(&text)
	if err == nil || !strings.Contains(err.Error(), "unable to encode 5 into text format") {
		t.Errorf("an int for a text parameter: %q, %v", text, err)
	}
}

type PgxUniqueRow struct {
	ID       int64 `orm:"primaryKey;autoIncrement"`
	Email    string
	ParentID *int64
}

func (PgxUniqueRow) TableName() string { return "orm_pgx_errors" }

// The server's errors keep their meaning through pgx: the ORM's constraint
// errors, and the SQLSTATE under them as a *pgconn.PgError.
func TestIntegrationPgxErrorsKeepTheirMeaning(t *testing.T) {
	db := openPostgres(t)
	ctx := context.Background()
	mustExec(t, db, `DROP TABLE IF EXISTS orm_pgx_errors`, `CREATE TABLE orm_pgx_errors (
		id BIGSERIAL PRIMARY KEY, email TEXT NOT NULL CONSTRAINT orm_pgx_errors_email_key UNIQUE,
		parent_id BIGINT CONSTRAINT orm_pgx_errors_parent_fkey REFERENCES orm_pgx_errors(id))`)
	t.Cleanup(func() { _, _ = db.SQLDB().Exec(`DROP TABLE IF EXISTS orm_pgx_errors`) })

	code := func(err error) string {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			return pgErr.Code
		}
		return ""
	}
	if _, err := db.Model[PgxUniqueRow]().Create(ctx, &PgxUniqueRow{Email: "a@example.com"}); err != nil {
		t.Fatal(err)
	}
	_, err := db.Model[PgxUniqueRow]().Create(ctx, &PgxUniqueRow{Email: "a@example.com"})
	var constraint *orm.ConstraintError
	if !errors.As(err, &constraint) || constraint.Kind != orm.ConstraintUnique || constraint.Constraint != "orm_pgx_errors_email_key" || code(err) != "23505" {
		t.Errorf("a duplicate: %v (%+v)", err, constraint)
	}
	missing := int64(999999)
	_, err = db.Model[PgxUniqueRow]().Create(ctx, &PgxUniqueRow{Email: "b@example.com", ParentID: &missing})
	if !errors.As(err, &constraint) || constraint.Kind != orm.ConstraintForeignKey || code(err) != "23503" {
		t.Errorf("a missing parent: %v (%+v)", err, constraint)
	}
	_, err = db.Exec(ctx, `INSERT INTO orm_pgx_errors (email) VALUES (NULL)`)
	if !errors.As(err, &constraint) || constraint.Kind != orm.ConstraintNotNull || len(constraint.Columns) != 1 || constraint.Columns[0] != "email" || code(err) != "23502" {
		t.Errorf("a NULL in a NOT NULL column: %v (%+v)", err, constraint)
	}

	// A row another transaction holds: NOWAIT and lock_timeout are 55P03.
	holding := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- db.Transaction(ctx, func(tx *orm.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT id FROM orm_pgx_errors WHERE email = 'a@example.com' FOR UPDATE`); err != nil {
				return err
			}
			close(holding)
			<-release
			return nil
		})
	}()
	<-holding
	err = db.Transaction(ctx, func(tx *orm.Tx) error {
		_, err := tx.Model[PgxUniqueRow]().Where(orm.Eq("email", "a@example.com")).ForUpdate().NoWait().First(ctx)
		return err
	})
	if code(err) != "55P03" {
		t.Errorf("NOWAIT on a held row: %v", err)
	}
	err = db.Transaction(ctx, func(tx *orm.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '50ms'`); err != nil {
			return err
		}
		_, err := tx.Model[PgxUniqueRow]().Where(orm.Eq("email", "a@example.com")).ForUpdate().First(ctx)
		return err
	})
	if code(err) != "55P03" {
		t.Errorf("lock_timeout on a held row: %v", err)
	}
	var skipped []PgxUniqueRow
	err = db.Transaction(ctx, func(tx *orm.Tx) error {
		var err error
		skipped, err = tx.Model[PgxUniqueRow]().ForUpdate().SkipLocked().All(ctx)
		return err
	})
	if err != nil || len(skipped) != 0 {
		t.Errorf("SKIP LOCKED read %v, %v; want the held row skipped", skipped, err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	// Two transactions each waiting on the other's row: 40P01 for one.
	if _, err := db.Model[PgxUniqueRow]().Create(ctx, &PgxUniqueRow{Email: "c@example.com"}); err != nil {
		t.Fatal(err)
	}
	locked := make(chan struct{}, 2)
	proceed := make(chan struct{})
	results := make(chan error, 2)
	cross := func(first, second string) {
		results <- db.Transaction(ctx, func(tx *orm.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE orm_pgx_errors SET email = email WHERE email = $1`, first); err != nil {
				return err
			}
			locked <- struct{}{}
			<-proceed
			_, err := tx.Exec(ctx, `UPDATE orm_pgx_errors SET email = email WHERE email = $1`, second)
			return err
		})
	}
	go cross("a@example.com", "c@example.com")
	go cross("c@example.com", "a@example.com")
	<-locked
	<-locked
	close(proceed)
	first, second := <-results, <-results
	if code(first) != "40P01" && code(second) != "40P01" {
		t.Errorf("a deadlock: %v and %v", first, second)
	}
}

// Text holding several statements runs whole when it has no arguments,
// over the simple protocol — which is how a migration's DDL runs.
func TestIntegrationPgxRunsSeveralStatementsWithoutArguments(t *testing.T) {
	db := openPostgres(t)
	mustExec(t, db, `DROP TABLE IF EXISTS orm_pgx_multi; CREATE TABLE orm_pgx_multi (id INT PRIMARY KEY);
		CREATE INDEX orm_pgx_multi_idx ON orm_pgx_multi (id); INSERT INTO orm_pgx_multi VALUES (1), (2)`)
	t.Cleanup(func() { _, _ = db.SQLDB().Exec(`DROP TABLE IF EXISTS orm_pgx_multi`) })
	var n int
	if err := db.SQLDB().QueryRow(`SELECT COUNT(*) FROM orm_pgx_multi`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("%d rows, %v", n, err)
	}
}

// default_query_exec_mode=exec in DB_PARAMS — the setting for a pooler that
// cannot keep prepared statements — reaches pgx, which then names none.
func TestIntegrationPgxExecModeFromParamsKeepsNoStatements(t *testing.T) {
	dsn := os.Getenv("ORM_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set ORM_POSTGRES_DSN to run the Postgres driver tests")
	}
	cfg, err := pgconn.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	count := func(params map[string]string) int {
		t.Helper()
		db, err := Connect(dbconfig.Connection{
			Driver: "postgres", Host: cfg.Host, Port: int(cfg.Port), Username: cfg.User,
			Password: cfg.Password, Database: cfg.Database, Params: params, MaxOpenConns: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var n int
		for range 3 {
			if err := db.SQLDB().QueryRow(`SELECT COUNT(*) FROM pg_prepared_statements WHERE $1::int > 0`, 1).Scan(&n); err != nil {
				t.Fatal(err)
			}
		}
		return n
	}
	if n := count(map[string]string{"sslmode": "disable"}); n == 0 {
		t.Fatal("pgx kept no statement by default; the test would prove nothing")
	}
	if n := count(map[string]string{"sslmode": "disable", "default_query_exec_mode": "exec"}); n != 0 {
		t.Errorf("with default_query_exec_mode=exec the connection holds %d prepared statements, want 0", n)
	}
}
