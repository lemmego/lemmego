package gpagorm

import (
	"context"
	"database/sql"
	"testing"

	"gorm.io/gorm"
	"lemmego.org/gpa"
)

func TestProviderSQLSurfaceAndRepositoryFactory(t *testing.T) {
	provider, cleanup := setupTestProvider(t)
	defer cleanup()
	ctx := context.Background()

	if repo := provider.Repository[TestUser](); repo == nil {
		t.Fatal("Repository() returned nil")
	}
	if db := provider.DB(); db == nil {
		t.Fatal("DB() returned nil")
	}
	if err := provider.Health(); err != nil {
		t.Fatalf("Health() = %v", err)
	}

	plain, err := provider.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx(nil) = %v", err)
	}
	if err := plain.(*gorm.DB).Rollback().Error; err != nil {
		t.Fatalf("rolling back GORM transaction: %v", err)
	}
	transaction, err := provider.BeginTx(ctx, &gpa.TxOptions{IsolationLevel: gpa.IsolationSerializable})
	if err != nil {
		t.Fatalf("BeginTx(options) = %v", err)
	}
	if err := transaction.(*sql.Tx).Rollback(); err != nil {
		t.Fatalf("rolling back SQL transaction: %v", err)
	}

	type providerCoverageModel struct {
		ID   uint `gorm:"primaryKey"`
		Name string
	}
	if err := provider.Migrate(&providerCoverageModel{}); err != nil {
		t.Fatalf("Migrate() = %v", err)
	}
	if _, err := provider.RawExec(ctx, `INSERT INTO provider_coverage_models (name) VALUES (?)`, "Ada"); err != nil {
		t.Fatalf("RawExec() insert = %v", err)
	}
	rows, err := provider.RawQuery(ctx, `SELECT name FROM provider_coverage_models WHERE name = ?`, "Ada")
	if err != nil || len(rows.([]map[string]interface{})) != 1 {
		t.Fatalf("RawQuery() = %#v, %v", rows, err)
	}
	result, err := provider.RawExec(ctx, `UPDATE provider_coverage_models SET name = ? WHERE name = ?`, "Grace", "Ada")
	if err != nil {
		t.Fatalf("RawExec() update = %v", err)
	}
	if got, err := result.RowsAffected(); err != nil || got != 1 {
		t.Fatalf("RowsAffected() = %d, want 1", got)
	}
	if _, err := provider.RawExec(ctx, `not valid sql`); err == nil {
		t.Fatal("RawExec() accepted invalid SQL")
	}
	if _, err := provider.RawQuery(ctx, `not valid sql`); err == nil {
		t.Fatal("RawQuery() accepted invalid SQL")
	}
}
