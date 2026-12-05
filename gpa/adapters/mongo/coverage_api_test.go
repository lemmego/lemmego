package gpamongo

import (
	"context"
	"errors"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"lemmego.org/gpa"
)

func TestMongoProviderDocumentAPI(t *testing.T) {
	repo, cleanup := setupTestRepository(t)
	defer cleanup()
	ctx := context.Background()
	provider := repo.provider

	if provider.Database() == nil || provider.Collection("coverage") == nil {
		t.Fatal("provider document accessors returned nil")
	}
	if _, err := provider.Watch(ctx, repo.collection.Name(), mongo.Pipeline{}); err == nil {
		t.Fatal("Watch unexpectedly succeeded on standalone MongoDB")
	}

	if err := provider.CreateIndex(ctx, repo.collection.Name(), bson.D{{Key: "name", Value: 1}}, &gpa.IndexOptions{
		Unique: true, Sparse: true, Background: true, Name: "coverage_name_unique",
	}); err != nil {
		t.Fatalf("CreateIndex: %v", err)
	}
	indexes, err := provider.ListIndexes(ctx, repo.collection.Name())
	if err != nil || len(indexes) < 2 {
		t.Fatalf("ListIndexes = %v, %v", indexes, err)
	}
	if err := provider.DropIndex(ctx, repo.collection.Name(), "coverage_name_unique"); err != nil {
		t.Fatalf("DropIndex: %v", err)
	}
	if _, err := provider.Aggregate(ctx, repo.collection.Name(), mongo.Pipeline{}); err != nil {
		t.Fatalf("provider Aggregate: %v", err)
	}

	doc := &TestDoc{Name: "Ada", Age: 36, Tags: []string{"ops"}}
	if err := repo.Create(ctx, doc); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := repo.CreateIndex(ctx, map[string]interface{}{"age": 1}, false); err != nil {
		t.Fatalf("repository CreateIndex: %v", err)
	}
	if err := repo.DropIndex(ctx, "age_1"); err != nil {
		t.Fatalf("repository DropIndex: %v", err)
	}

	found, err := repo.FindByDocument(ctx, map[string]interface{}{"name": "Ada"})
	if err != nil || len(found) != 1 {
		t.Fatalf("FindByDocument = %v, %v", found, err)
	}
	updated, err := repo.UpdateDocument(ctx, doc.ID, map[string]interface{}{"$set": bson.M{"age": 37}})
	if err != nil || updated != 1 {
		t.Fatalf("UpdateDocument = %d, %v", updated, err)
	}
	updated, err = repo.UpdateManyDocuments(ctx, map[string]interface{}{"name": "Ada"}, map[string]interface{}{"$set": bson.M{"tags": []string{"field"}}})
	if err != nil || updated != 1 {
		t.Fatalf("UpdateManyDocuments = %d, %v", updated, err)
	}
	replaced, err := repo.ReplaceDocument(ctx, doc.ID, &TestDoc{Name: "Ada Lovelace", Age: 37})
	if err != nil || replaced.Name != "Ada Lovelace" {
		t.Fatalf("ReplaceDocument = %#v, %v", replaced, err)
	}

	aggregated, err := repo.Aggregate(ctx, []map[string]interface{}{{"$match": map[string]interface{}{"name": "Ada Lovelace"}}})
	if err != nil || len(aggregated) != 1 {
		t.Fatalf("repository Aggregate = %v, %v", aggregated, err)
	}
	distinct, err := repo.Distinct(ctx, "name", map[string]interface{}{})
	if err != nil || len(distinct) != 1 {
		t.Fatalf("Distinct = %v, %v", distinct, err)
	}
	if _, err := repo.TextSearch(ctx, "Lovelace"); err == nil {
		t.Fatal("TextSearch unexpectedly worked without a text index")
	}

	info, err := repo.GetEntityInfo()
	if err != nil || info.Name != "TestDoc" || len(info.Fields) == 0 || len(info.PrimaryKey) != 1 {
		t.Fatalf("GetEntityInfo = %#v, %v", info, err)
	}
	if err := repo.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := repo.RawQuery(ctx, "select 1", nil); !gpa.IsErrorType(err, gpa.ErrorTypeUnsupported) {
		t.Fatalf("RawQuery error = %v", err)
	}
	if _, err := repo.RawExec(ctx, "update", nil); !gpa.IsErrorType(err, gpa.ErrorTypeUnsupported) {
		t.Fatalf("RawExec error = %v", err)
	}
	if err := repo.DropCollection(ctx); err != nil {
		t.Fatalf("DropCollection: %v", err)
	}
	if err := repo.CreateCollection(ctx); err != nil {
		t.Fatalf("CreateCollection: %v", err)
	}
}

func TestMongoErrorConstructorsAndConversions(t *testing.T) {
	constructors := []struct {
		name     string
		err      error
		typeName gpa.ErrorType
	}{
		{"not found", NewNotFoundError("missing"), gpa.ErrorTypeNotFound},
		{"validation", NewValidationError("invalid"), gpa.ErrorTypeValidation},
		{"duplicate", NewDuplicateError("duplicate"), gpa.ErrorTypeDuplicate},
		{"connection", NewConnectionError("offline", errors.New("network")), gpa.ErrorTypeConnection},
		{"transaction", NewTransactionError("transaction", errors.New("transaction")), gpa.ErrorTypeTransaction},
		{"timeout", NewTimeoutError("timeout", errors.New("timeout")), gpa.ErrorTypeTimeout},
		{"unsupported", NewUnsupportedError("unsupported"), gpa.ErrorTypeUnsupported},
	}
	for _, tc := range constructors {
		t.Run(tc.name, func(t *testing.T) {
			if !gpa.IsErrorType(tc.err, tc.typeName) {
				t.Fatalf("error %v is not type %s", tc.err, tc.typeName)
			}
		})
	}

	conversions := []struct {
		err  error
		want gpa.ErrorType
	}{
		{mongo.ErrNilDocument, gpa.ErrorTypeValidation},
		{mongo.ErrNilValue, gpa.ErrorTypeValidation},
		{mongo.WriteException{WriteErrors: []mongo.WriteError{{Code: 121}}}, gpa.ErrorTypeValidation},
		{mongo.BulkWriteException{WriteErrors: []mongo.BulkWriteError{{Code: 11000}}}, gpa.ErrorTypeDuplicate},
		{mongo.CommandError{Code: 26}, gpa.ErrorTypeNotFound},
		{mongo.CommandError{Code: 13}, gpa.ErrorTypeConnection},
		{mongo.CommandError{Code: 251}, gpa.ErrorTypeTransaction},
		{errors.New("invalid query"), gpa.ErrorTypeValidation},
		{errors.New("connection lost"), gpa.ErrorTypeConnection},
		{errors.New("request timeout"), gpa.ErrorTypeTimeout},
		{errors.New("unexpected"), gpa.ErrorTypeConnection},
	}
	for _, tc := range conversions {
		if got := convertMongoError(tc.err); !gpa.IsErrorType(got, tc.want) {
			t.Errorf("convertMongoError(%v) = %v, want %s", tc.err, got, tc.want)
		}
	}
}

func TestMongoCollectionMetadataHandlesValueEntities(t *testing.T) {
	if got := getCollectionName(TestDoc{}); got != "testdocs" {
		t.Fatalf("getCollectionName = %q", got)
	}
}
