package gpabun

import (
	"context"
	"testing"

	"lemmego.org/gpa"
)

func TestProviderSQLSurfaceAndRepositoryFactories(t *testing.T) {
	provider, err := NewProvider(gpa.Config{Driver: "sqlite", Database: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	defer provider.Close()
	ctx := context.Background()

	if provider.DB() == nil {
		t.Fatal("DB() returned nil")
	}
	plain, err := provider.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx(nil) = %v", err)
	}
	if err := plain.(interface{ Rollback() error }).Rollback(); err != nil {
		t.Fatalf("plain transaction rollback = %v", err)
	}
	tx, err := provider.BeginTx(ctx, &gpa.TxOptions{ReadOnly: true, IsolationLevel: gpa.IsolationSerializable})
	if err != nil {
		t.Fatalf("BeginTx(options) = %v", err)
	}
	if err := tx.(interface{ Rollback() error }).Rollback(); err != nil {
		t.Fatalf("transaction rollback = %v", err)
	}
	if err := provider.Migrate(struct{ Value string }{}); err != nil {
		t.Fatalf("Migrate() = %v", err)
	}

	if _, err := provider.RawExec(ctx, `CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT)`); err != nil {
		t.Fatalf("RawExec(create) = %v", err)
	}
	if _, err := provider.RawExec(ctx, `INSERT INTO notes (body) VALUES (?)`, "hello"); err != nil {
		t.Fatalf("RawExec(insert) = %v", err)
	}
	rows, err := provider.RawQuery(ctx, `SELECT body FROM notes WHERE body = ?`, "hello")
	if err != nil || len(rows.([]map[string]interface{})) != 1 {
		t.Fatalf("RawQuery() = %#v, %v", rows, err)
	}
	result, err := provider.RawExec(ctx, `UPDATE notes SET body = ? WHERE body = ?`, "updated", "hello")
	if err != nil {
		t.Fatalf("RawExec(update) = %v", err)
	}
	if got, err := result.RowsAffected(); err != nil || got != 1 {
		t.Fatalf("RowsAffected() = %d, %v", got, err)
	}
	if _, err := provider.RawQuery(ctx, `not valid sql`); err == nil {
		t.Fatal("RawQuery() accepted invalid SQL")
	}
	if _, err := provider.RawExec(ctx, `not valid sql`); err == nil {
		t.Fatal("RawExec() accepted invalid SQL")
	}

	if repo := provider.Repository[struct{}](); repo == nil || GetRepository[struct{}](provider) == nil {
		t.Fatal("an explicit provider did not create a repository")
	}
	gpa.RegisterDefault[*Provider](provider)
	if GetRepository[struct{}]() == nil || GetRepositoryByName[struct{}]() == nil {
		t.Fatal("default repository lookup failed")
	}
	gpa.Register[*Provider]("coverage-named", provider)
	if GetRepositoryByName[struct{}]("coverage-named") == nil {
		t.Fatal("named repository lookup failed")
	}
}
