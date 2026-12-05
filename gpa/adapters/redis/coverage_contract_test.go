package gparedis

import (
	"context"
	"slices"
	"testing"
	"time"

	"lemmego.org/gpa"
)

func TestProviderKeyValueOperationsAndMetadata(t *testing.T) {
	repo, client, cleanup := newContractRepository(t)
	defer cleanup()
	provider := repo.provider
	ctx := context.Background()

	if provider.Client() != client {
		t.Fatal("Client did not return the configured Redis client")
	}
	if err := provider.Health(); err != nil {
		t.Fatalf("Health: %v", err)
	}
	if err := provider.Configure(gpa.Config{Options: map[string]interface{}{
		"redis": map[string]interface{}{"key_prefix": "configured:"},
	}}); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if provider.repositoryKeyPrefix != "configured:" {
		t.Fatalf("configured key prefix = %q", provider.repositoryKeyPrefix)
	}

	if err := provider.Set(ctx, "raw", "value", time.Minute); err != nil {
		t.Fatalf("Set: %v", err)
	}
	value, err := provider.Get(ctx, "raw")
	if err != nil || value != "value" {
		t.Fatalf("Get = %v, %v; want value", value, err)
	}
	exists, err := provider.Exists(ctx, "raw")
	if err != nil || !exists {
		t.Fatalf("Exists = %v, %v; want true", exists, err)
	}
	keys, err := provider.Keys(ctx, "r*")
	if err != nil || !slices.Contains(keys, "raw") {
		t.Fatalf("Keys = %v, %v; want raw", keys, err)
	}
	if err := provider.Expire(ctx, "raw", 2*time.Minute); err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if ttl, err := provider.TTL(ctx, "raw"); err != nil || ttl <= 0 {
		t.Fatalf("TTL = %v, %v; want positive duration", ttl, err)
	}
	if err := provider.Delete(ctx, "raw"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if exists, err := provider.Exists(ctx, "raw"); err != nil || exists {
		t.Fatalf("Exists after Delete = %v, %v; want false", exists, err)
	}

	features := provider.SupportedFeatures()
	info := provider.ProviderInfo()
	if len(features) != 5 || info.Name != "Redis" || info.DatabaseType != gpa.DatabaseTypeKV || len(info.Features) != len(features) {
		t.Fatalf("provider metadata = %+v, features = %v", info, features)
	}
	created := provider.Repository[TestValue]()
	if err := created.Set(ctx, "created", &TestValue{ID: "created"}); err != nil {
		t.Fatalf("Repository.Set: %v", err)
	}
	if GetRepository[TestValue](provider) == nil {
		t.Fatal("GetRepository returned nil")
	}
}

func TestUnsupportedRepositoryOperationsReportTheirLimit(t *testing.T) {
	repo, _, cleanup := newContractRepository(t)
	defer cleanup()
	ctx := context.Background()
	entity := &TestValue{ID: "one"}
	check := func(name string, err error) {
		t.Helper()
		if !gpa.IsErrorType(err, gpa.ErrorTypeUnsupported) {
			t.Errorf("%s error = %v, want unsupported", name, err)
		}
	}

	check("Create", repo.Create(ctx, entity))
	check("CreateBatch", repo.CreateBatch(ctx, []*TestValue{entity}))
	if _, err := repo.FindByID(ctx, "one"); err == nil || !gpa.IsErrorType(err, gpa.ErrorTypeUnsupported) {
		t.Errorf("FindByID error = %v, want unsupported", err)
	}
	if _, err := repo.FindAll(ctx); err == nil || !gpa.IsErrorType(err, gpa.ErrorTypeUnsupported) {
		t.Errorf("FindAll error = %v, want unsupported", err)
	}
	check("Update", repo.Update(ctx, entity))
	check("UpdatePartial", repo.UpdatePartial(ctx, "one", map[string]interface{}{"name": "changed"}))
	check("Delete", repo.Delete(ctx, "one"))
	check("DeleteByCondition", repo.DeleteByCondition(ctx, nil))
	if _, err := repo.Query(ctx); err == nil || !gpa.IsErrorType(err, gpa.ErrorTypeUnsupported) {
		t.Errorf("Query error = %v, want unsupported", err)
	}
	if _, err := repo.QueryOne(ctx); err == nil || !gpa.IsErrorType(err, gpa.ErrorTypeUnsupported) {
		t.Errorf("QueryOne error = %v, want unsupported", err)
	}
	if _, err := repo.Count(ctx); err == nil || !gpa.IsErrorType(err, gpa.ErrorTypeUnsupported) {
		t.Errorf("Count error = %v, want unsupported", err)
	}
	if _, err := repo.Exists(ctx); err == nil || !gpa.IsErrorType(err, gpa.ErrorTypeUnsupported) {
		t.Errorf("Exists error = %v, want unsupported", err)
	}
	check("Transaction", repo.Transaction(ctx, nil))
	if _, err := repo.RawQuery(ctx, "", nil); err == nil || !gpa.IsErrorType(err, gpa.ErrorTypeUnsupported) {
		t.Errorf("RawQuery error = %v, want unsupported", err)
	}
	if _, err := repo.RawExec(ctx, "", nil); err == nil || !gpa.IsErrorType(err, gpa.ErrorTypeUnsupported) {
		t.Errorf("RawExec error = %v, want unsupported", err)
	}
	if err := repo.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if info, err := repo.GetEntityInfo(); err != nil || info.Name == "" || info.TableName != repo.keyPrefix {
		t.Errorf("GetEntityInfo = %+v, %v", info, err)
	}
}
