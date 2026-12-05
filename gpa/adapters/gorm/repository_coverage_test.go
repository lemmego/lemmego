package gpagorm

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"lemmego.org/gpa"
)

type CoverageRecord struct {
	ID   uint   `gorm:"primaryKey"`
	Name string `gorm:"size:120;index"`
	Age  int
}

func TestRepositoryManagementAndSQLMethods(t *testing.T) {
	provider, cleanup := setupTestProvider(t)
	defer cleanup()
	ctx := context.Background()
	repo := NewRepository[CoverageRecord](provider.db, provider)

	if err := repo.CreateTable(ctx); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateTable(ctx); err == nil {
		t.Fatal("CreateTable accepted a table that already exists")
	}
	if err := repo.MigrateTable(ctx); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateIndex(ctx, []string{"name"}, true); err == nil {
		t.Fatal("CreateIndex accepted an index that already exists from the model tag")
	}
	if err := repo.DropIndex(ctx, "idx_coverage_records_name"); err != nil {
		t.Fatal(err)
	}

	if err := repo.CreateBatch(ctx, []*CoverageRecord{{Name: "Ada", Age: 37}, {Name: "Lin", Age: 28}}); err != nil {
		t.Fatal(err)
	}
	rows, err := repo.FindBySQL(ctx, "SELECT * FROM coverage_records WHERE age >= ?", []interface{}{30})
	if err != nil || len(rows) != 1 || rows[0].Name != "Ada" {
		t.Fatalf("FindBySQL() = %#v, err=%v", rows, err)
	}
	if _, err := repo.ExecSQL(ctx, "UPDATE coverage_records SET age = ? WHERE name = ?", 29, "Lin"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.FindWithRelations(ctx, nil, gpa.OrderBy("age", gpa.OrderAsc)); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.FindByIDWithRelations(ctx, rows[0].ID, nil); err != nil {
		t.Fatal(err)
	}

	status, err := repo.GetMigrationStatus(ctx)
	if err != nil || !status.TableExists || status.NeedsMigration {
		t.Fatalf("migration status = %#v, err=%v", status, err)
	}
	info, err := repo.GetTableInfo(ctx)
	if err != nil || info.Name != "coverage_records" || len(info.Columns) < 3 {
		t.Fatalf("table info = %#v, err=%v", info, err)
	}

	tx := &Transaction[CoverageRecord]{Repository: repo}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := tx.SetSavepoint("coverage_sp"); err != nil {
		t.Fatal(err)
	}
	if err := tx.RollbackToSavepoint("coverage_sp"); err != nil {
		t.Fatal(err)
	}

	if err := repo.DropTable(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestGormHookLoggerAndFieldNameValidation(t *testing.T) {
	for _, tc := range []struct {
		value string
		valid bool
	}{
		{"users", true}, {"_private.field2", true}, {"users; DROP TABLE users", false}, {"1column", false},
	} {
		if got := isValidTableName(tc.value); got != tc.valid {
			t.Errorf("isValidTableName(%q) = %t, want %t", tc.value, got, tc.valid)
		}
		if err := validateFieldName(tc.value); (err == nil) != tc.valid {
			t.Errorf("validateFieldName(%q) error = %v", tc.value, err)
		}
	}
	if message := (&FieldValidationError{Field: "unsafe", Reason: "bad field"}).Error(); !strings.Contains(message, "unsafe") {
		t.Fatalf("field validation message = %q", message)
	}

	var output strings.Builder
	logger := NewHookLogger(slog.New(slog.NewTextHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})))
	err := errors.New("hook failed")
	logger.LogHookError(context.Background(), &CoverageRecord{}, "create", "BeforeCreate", err)
	logger.LogValidationError(context.Background(), CoverageRecord{}, err)
	logger.LogHookSuccess(context.Background(), &CoverageRecord{}, "create", "AfterCreate")
	if output.Len() == 0 {
		t.Fatal("hook logger emitted no diagnostic output")
	}

	quiet := NewHookLogger(slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
	quiet.LogHookSuccess(context.Background(), &CoverageRecord{}, "create", "AfterCreate")
	quiet.LogHookError(context.Background(), nil, "create", "BeforeCreate", nil)
	quiet.LogValidationError(context.Background(), nil, nil)
	for _, hookLog := range []func(){
		func() { LogAfterCreateError(context.Background(), nil, err) },
		func() { LogAfterUpdateError(context.Background(), nil, err) },
		func() { LogAfterDeleteError(context.Background(), nil, err) },
		func() { LogAfterFindError(context.Background(), nil, err) },
		func() { LogBeforeCreateError(context.Background(), nil, err) },
		func() { LogBeforeUpdateError(context.Background(), nil, err) },
		func() { LogBeforeDeleteError(context.Background(), nil, err) },
		func() { LogValidationError(context.Background(), nil, err) },
	} {
		hookLog()
	}

	hookErr := NewHookError("BeforeCreate", "invalid", err)
	if hookErr.Error() == "" || !errors.Is(hookErr, err) {
		t.Fatalf("HookError = %v", hookErr)
	}
}
