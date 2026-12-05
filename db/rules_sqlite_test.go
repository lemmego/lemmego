package db

import (
	"database/sql"
	"errors"
	"testing"

	_ "github.com/glebarez/go-sqlite"
	"lemmego.org/app"
)

func TestUniqueAndExistsAgainstTheRegisteredConnection(t *testing.T) {
	sqlDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	sqlDB.SetMaxOpenConns(1)
	if _, err := sqlDB.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT NOT NULL); INSERT INTO users (id, email) VALUES (1, 'ada@example.com'), (2, 'grace@example.com')`); err != nil {
		t.Fatal(err)
	}

	conn := &sqlFakeConnection{db: sqlDB, dialect: SQLite}
	application := app.Configure(app.WithProviders([]app.Provider{
		app.ProviderFunc(func(p *app.ProviderContext) error {
			_, err := Register(p, conn)
			return err
		}),
	}))
	if err := application.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Shutdown(t.Context()) })

	for _, tc := range []struct {
		name string
		rule func(any) (bool, string, error)
		val  any
		ok   bool
		key  string
	}{
		{name: "duplicate is not unique", rule: Unique(application, "users", "email"), val: "ada@example.com", key: "validation.unique"},
		{name: "same row can keep its value", rule: Unique(application, "users", "email", 1), val: "ada@example.com", ok: true},
		{name: "other row still conflicts when except is set", rule: Unique(application, "users", "email", 1), val: "grace@example.com", key: "validation.unique"},
		{name: "unique value passes", rule: Unique(application, "users", "email"), val: "lin@example.com", ok: true},
		{name: "existing value passes", rule: Exists(application, "users", "id"), val: 2, ok: true},
		{name: "missing value fails", rule: Exists(application, "users", "id"), val: 99, key: "validation.exists"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, key, err := tc.rule(tc.val)
			if err != nil {
				t.Fatalf("rule returned error: %v", err)
			}
			if ok != tc.ok || key != tc.key {
				t.Fatalf("rule = (%v, %q), want (%v, %q)", ok, key, tc.ok, tc.key)
			}
		})
	}

	_, _, err = Unique(application, "users; DROP TABLE users", "email")("x")
	if !errors.Is(err, ErrBadIdentifier) {
		t.Fatalf("invalid identifier error = %v, want ErrBadIdentifier", err)
	}
}

type sqlFakeConnection struct {
	db      *sql.DB
	dialect Dialect
}

func (f *sqlFakeConnection) SQLDB() *sql.DB   { return f.db }
func (f *sqlFakeConnection) Dialect() Dialect { return f.dialect }
func (f *sqlFakeConnection) Name() string     { return "coverage" }
