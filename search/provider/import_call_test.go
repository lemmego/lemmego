package provider

import (
	"context"
	"testing"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/search"
	"lemmego.org/search/engine/memory"
)

// Import is search:import as a call, for a scheduled re-sync: reached through
// the registered provider, it walks every Importable to the end and reports
// how many documents it wrote.
func TestImportIndexesEverythingThroughTheRegisteredProvider(t *testing.T) {
	posts := &fixture{index: "posts", count: 23}
	articles := &fixture{index: "articles", count: 4}
	a := apptest.New(t, apptest.WithProviders(&Provider{Engine: memory.New(),
		Importables: []search.Importable{posts, articles}}))

	p, ok := app.Lookup[*Provider](a.App())
	if !ok || p == nil {
		t.Fatal("the provider did not register itself, so nothing can call Import")
	}
	count, err := p.Import(context.Background(), "")
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if count != 27 {
		t.Fatalf("Import wrote %d documents, want 27", count)
	}
}

// Naming an index imports only that one.
func TestImportOfOneIndexLeavesTheOthers(t *testing.T) {
	posts := &fixture{index: "posts", count: 3}
	articles := &fixture{index: "articles", count: 4}
	p := &Provider{engine: memory.New(), Importables: []search.Importable{posts, articles}}

	count, err := p.Import(context.Background(), "articles")
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if count != 4 || posts.batches != 0 {
		t.Fatalf("Import wrote %d after %d posts batches, want 4 and none", count, posts.batches)
	}
	if _, err := p.Import(context.Background(), "comments"); err == nil {
		t.Fatal("Import of an index nothing declares returned no error")
	}
}

// A walk that fails part-way reports what it wrote and the error.
func TestImportReportsAStuckWalk(t *testing.T) {
	p := &Provider{engine: memory.New(), Importables: []search.Importable{&fixture{index: "posts", count: 30, stuck: true}}}
	if _, err := p.Import(context.Background(), ""); err == nil {
		t.Fatal("Import of an Importable that never advances returned no error")
	}
}
