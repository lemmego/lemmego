package gpaorm

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/glebarez/go-sqlite"
	"lemmego.org/gpa"
	"lemmego.org/orm"
)

func TestProviderDelegatesItsSQLSurfaceToTheSharedORM(t *testing.T) {
	sqlDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	ormDB := orm.Open(sqlDB, orm.SQLite())
	provider := New(ormDB)
	defer provider.Close()
	ctx := context.Background()

	if provider.ORM() != ormDB || provider.DB() != sqlDB {
		t.Fatal("provider did not return the wrapped ORM and SQL handles")
	}
	if err := provider.Configure(gpa.Config{MaxOpenConns: 2, MaxIdleConns: 1}); err != nil {
		t.Fatalf("Configure() = %v", err)
	}
	if err := provider.Health(); err != nil {
		t.Fatalf("Health() = %v", err)
	}
	if provider.Repository[struct{}]() == nil || GetRepository[struct{}](provider) == nil {
		t.Fatal("explicit repository construction returned nil")
	}
	if got := provider.ProviderInfo(); got.Name != ProviderName || got.Version != Version || len(got.Features) == 0 {
		t.Fatalf("ProviderInfo() = %+v", got)
	}

	for _, level := range []gpa.IsolationLevel{
		gpa.IsolationDefault,
		gpa.IsolationReadUncommitted,
		gpa.IsolationReadCommitted,
		gpa.IsolationRepeatableRead,
		gpa.IsolationSerializable,
		"UNKNOWN",
	} {
		if got := isolationLevel(level); got < sql.LevelDefault || got > sql.LevelSerializable {
			t.Fatalf("isolationLevel(%q) = %v", level, got)
		}
	}
	transaction, err := provider.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx(nil) = %v", err)
	}
	if err := transaction.(*orm.Tx).Rollback(); err != nil {
		t.Fatalf("rollback = %v", err)
	}
	transaction, err = provider.BeginTx(ctx, &gpa.TxOptions{ReadOnly: true, IsolationLevel: gpa.IsolationSerializable})
	if err != nil {
		t.Fatalf("BeginTx(options) = %v", err)
	}
	if err := transaction.(*orm.Tx).Rollback(); err != nil {
		t.Fatalf("rollback = %v", err)
	}
	if err := provider.Migrate(struct{}{}); err == nil {
		t.Fatal("Migrate() should explain that DDL belongs to lemmego.org/migration")
	}

	if _, err := provider.RawExec(ctx, `CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT)`); err != nil {
		t.Fatalf("RawExec(create) = %v", err)
	}
	if _, err := provider.RawExec(ctx, `INSERT INTO notes (body) VALUES (?)`, "hello"); err != nil {
		t.Fatalf("RawExec(insert) = %v", err)
	}
	rows, err := provider.RawQuery(ctx, `SELECT body FROM notes WHERE body = ?`, "hello")
	if err != nil {
		t.Fatalf("RawQuery() = %v", err)
	}
	defer rows.(*sql.Rows).Close()
	if !rows.(*sql.Rows).Next() {
		t.Fatal("RawQuery() returned no row")
	}
	var body string
	if err := rows.(*sql.Rows).Scan(&body); err != nil || body != "hello" {
		t.Fatalf("RawQuery row = %q, %v", body, err)
	}
	if _, err := provider.RawExec(ctx, `not valid sql`); err == nil {
		t.Fatal("RawExec() accepted invalid SQL")
	}
	if _, err := provider.RawQuery(ctx, `not valid sql`); err == nil {
		t.Fatal("RawQuery() accepted invalid SQL")
	}
}
