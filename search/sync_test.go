package search

import (
	"context"
	"errors"
	"testing"
)

type syncFixture struct {
	index, key string
	searchable bool
	fields     map[string]any
}

func (m syncFixture) SearchIndex() string            { return m.index }
func (m syncFixture) SearchKey() string              { return m.key }
func (m syncFixture) SearchDocument() map[string]any { return m.fields }
func (m syncFixture) ShouldBeSearchable() bool       { return m.searchable }

type nonConditionalFixture struct {
	index, key string
	fields     map[string]any
}

func (m nonConditionalFixture) SearchIndex() string            { return m.index }
func (m nonConditionalFixture) SearchKey() string              { return m.key }
func (m nonConditionalFixture) SearchDocument() map[string]any { return m.fields }

func TestSyncIndexesSearchableModelsAndRemovesWithdrawnOnes(t *testing.T) {
	engine := &fakeEngine{}
	models := []any{
		syncFixture{index: "posts", key: "published-1", searchable: true, fields: map[string]any{"title": "Published"}},
		syncFixture{index: "posts", key: "draft-2", searchable: false, fields: map[string]any{"title": "Draft"}},
		nonConditionalFixture{index: "people", key: "person_3", fields: map[string]any{"name": "Ada"}},
		struct{}{},
	}

	if err := Sync(context.Background(), engine, models...); err != nil {
		t.Fatal(err)
	}
	if len(engine.indexed) != 2 {
		t.Fatalf("indexed %d documents, want 2", len(engine.indexed))
	}
	if engine.indexed[0].Key != "published-1" || engine.indexed[1].Key != "person_3" {
		t.Fatalf("indexed keys = %#v", []string{engine.indexed[0].Key, engine.indexed[1].Key})
	}
	if got := engine.unindexd["posts"]; len(got) != 1 || got[0] != "draft-2" {
		t.Fatalf("withdrawn posts = %#v", got)
	}

	if err := SyncOne(context.Background(), engine, models[0].(syncFixture)); err != nil {
		t.Fatalf("SyncOne() error = %v", err)
	}
	if len(engine.indexed) != 3 {
		t.Fatalf("SyncOne() left %d indexed documents, want 3", len(engine.indexed))
	}
}

type searchOnlyEngine struct{}

func (searchOnlyEngine) Name() string               { return "search-only" }
func (searchOnlyEngine) Capabilities() Capabilities { return Capabilities{} }
func (searchOnlyEngine) Supports(Source) error      { return nil }
func (searchOnlyEngine) MultiSearch(context.Context, []SearchRequest) ([]SearchResult, error) {
	return nil, nil
}

func TestSyncRequiresAnEngineWithItsOwnIndex(t *testing.T) {
	err := Sync(context.Background(), searchOnlyEngine{}, syncFixture{index: "posts", key: "1"})
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Sync() error = %v, want ErrUnsupported", err)
	}
}

type failingIndexer struct {
	fakeEngine
	indexErr   error
	unindexErr error
}

func (e *failingIndexer) Index(context.Context, []Document) error         { return e.indexErr }
func (e *failingIndexer) Unindex(context.Context, string, []string) error { return e.unindexErr }

func TestSyncJoinsIndexAndRemovalErrors(t *testing.T) {
	indexErr := errors.New("index unavailable")
	unindexErr := errors.New("remove unavailable")
	engine := &failingIndexer{indexErr: indexErr, unindexErr: unindexErr}
	err := Sync(context.Background(), engine,
		nonConditionalFixture{index: "people", key: "new-1", fields: map[string]any{"name": "Ada"}},
		syncFixture{index: "posts", key: "draft-2", searchable: false},
	)
	if !errors.Is(err, indexErr) || !errors.Is(err, unindexErr) {
		t.Fatalf("Sync() error = %v, want both index and unindex failures", err)
	}
}

func TestForgetIgnoresNonIndexableValuesAndRejectsInvalidKeys(t *testing.T) {
	engine := &fakeEngine{}
	err := Forget(context.Background(), engine,
		struct{}{},
		syncFixture{index: "people", key: "person-1"},
		syncFixture{index: "people", key: "bad/key"},
	)
	if !errors.Is(err, ErrBadKey) {
		t.Fatalf("Forget() error = %v, want ErrBadKey", err)
	}
	if got := engine.unindexd["people"]; len(got) != 1 || got[0] != "person-1" {
		t.Fatalf("forgotten keys = %#v", got)
	}
}
