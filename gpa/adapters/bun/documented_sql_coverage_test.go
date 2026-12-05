package gpabun

import (
	"context"
	"testing"

	"lemmego.org/gpa"
)

func TestBunRawAndRelationRepositoryOperations(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	defer cleanup()
	ctx := context.Background()
	user := &TestUser{Name: "Ada", Email: "ada@example.test", Age: 36}
	if err := repo.Create(ctx, user); err != nil {
		t.Fatal(err)
	}

	bySQL, err := repo.FindBySQL(ctx, "SELECT * FROM test_users WHERE id = ?", []interface{}{user.ID})
	if err != nil || len(bySQL) != 1 || bySQL[0].Name != user.Name {
		t.Fatalf("FindBySQL = %#v, %v", bySQL, err)
	}
	result, err := repo.ExecSQL(ctx, "UPDATE test_users SET age = ? WHERE id = ?", 37, user.ID)
	if err != nil || result == nil {
		t.Fatalf("ExecSQL result = %v, %v", result, err)
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		t.Fatalf("ExecSQL affected = %d, %v", affected, err)
	}
	all, err := repo.FindWithRelations(ctx, nil)
	if err != nil || len(all) != 1 {
		t.Fatalf("FindWithRelations = %#v, %v", all, err)
	}
	withRelations, err := repo.FindByIDWithRelations(ctx, user.ID, nil)
	if err != nil || withRelations == nil || withRelations.ID != user.ID {
		t.Fatalf("FindByIDWithRelations = %#v, %v", withRelations, err)
	}

	if err := repo.CreateIndex(ctx, []string{"email"}, true); err != nil {
		t.Fatalf("CreateIndex: %v", err)
	}
	var indexes []string
	if err := repo.db.NewRaw("SELECT name FROM pragma_index_list('test_users')").Scan(ctx, &indexes); err != nil {
		t.Fatalf("list indexes: %v", err)
	}
	var indexName string
	for _, name := range indexes {
		if name != "" && name != "sqlite_autoindex_test_users_1" {
			indexName = name
		}
	}
	if indexName == "" {
		t.Fatalf("CreateIndex produced no named index: %#v", indexes)
	}
	if err := repo.DropIndex(ctx, indexName); err != nil {
		t.Fatalf("DropIndex(%q): %v", indexName, err)
	}

	if err := repo.DropTable(ctx); err != nil {
		t.Fatalf("DropTable: %v", err)
	}
	if err := repo.CreateTable(ctx); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	if _, err := repo.FindAll(ctx, gpa.Limit(1)); err != nil {
		t.Fatalf("FindAll after table recreation: %v", err)
	}
}
