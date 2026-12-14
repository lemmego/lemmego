package typesense_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lemmego.org/search"
	"lemmego.org/search/engine/typesense"
)

func TestMultiSearchMapsResultsAndAvoidsQueriesForAnonymousPrivateSources(t *testing.T) {
	var query map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/multi_search" || r.Header.Get("X-TYPESENSE-API-KEY") != "search" {
			t.Errorf("request = %s %s, key=%q", r.Method, r.URL.Path, r.Header.Get("X-TYPESENSE-API-KEY"))
		}
		if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
			t.Errorf("decode multi-search: %v", err)
		}
		_, _ = fmt.Fprint(w, `{"results":[{"found":3,"hits":[{"document":{"id":"42","name":"Ada","role":"Lead","url":"/workers/42"},"highlights":[{"field":"name","snippet":"<mark>Ada</mark>"}],"text_match":0.9}]}]}`)
	}))
	defer server.Close()
	engine, err := typesense.New(search.TypesenseConfig{Host: server.URL, SearchAPIKey: "search"}, "tenant")
	if err != nil {
		t.Fatal(err)
	}
	source := typesense.Source{
		Collection: "workers", QueryBy: []string{"name"}, Title: "name", Subtitle: "role", URL: "url", Snippet: []string{"name"}, AtIndexTime: true,
	}
	private := typesense.Source{Collection: "private", QueryBy: []string{"name"}, OwnerAttribute: "owner_id", Filterable: []string{"owner_id"}}
	results, err := engine.MultiSearch(context.Background(), []search.SearchRequest{
		{Source: source, Text: "Ada", Limit: 2},
		{Source: private, Text: "secret", Limit: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || len(results[0].Hits) != 1 || results[0].Total != 3 || !results[0].More || len(results[1].Hits) != 0 {
		t.Fatalf("search results = %+v", results)
	}
	hit := results[0].Hits[0]
	if hit.Key != "42" || hit.ID != 42 || hit.Title != "Ada" || hit.Subtitle != "Lead" || hit.URL != "/workers/42" || hit.Headline != "<mark>Ada</mark>" || hit.Rank != 0.9 {
		t.Fatalf("mapped hit = %+v", hit)
	}
	searches := query["searches"].([]any)
	if len(searches) != 1 || searches[0].(map[string]any)["collection"] != "tenant_workers" {
		t.Fatalf("Typesense search payload = %+v", query)
	}
	if empty, err := engine.MultiSearch(context.Background(), nil); err != nil || empty != nil {
		t.Fatalf("empty MultiSearch = %v, %v", empty, err)
	}
}

func TestMultiSearchRejectsInvalidContracts(t *testing.T) {
	for _, response := range []string{`{}`, `{"results":[]}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, response) }))
		engine, _ := typesense.New(search.TypesenseConfig{Host: server.URL, SearchAPIKey: "search"}, "")
		_, err := engine.MultiSearch(context.Background(), []search.SearchRequest{{Source: typesense.Source{Collection: "w", QueryBy: []string{"name"}, AtIndexTime: true}, Limit: 1}})
		server.Close()
		if err == nil {
			t.Errorf("MultiSearch accepted response %s", response)
		}
	}
	engine, _ := typesense.New(search.TypesenseConfig{Host: "http://localhost:8108", SearchAPIKey: "search"}, "")
	if _, err := engine.MultiSearch(context.Background(), []search.SearchRequest{{Source: typesense.Source{Collection: "w", QueryBy: []string{"name"}, AtIndexTime: true}, Limit: 0}}); err == nil {
		t.Error("MultiSearch accepted an invalid page size")
	}
	if _, err := engine.MultiSearch(context.Background(), []search.SearchRequest{{Source: typesense.Source{Collection: "w", QueryBy: []string{"name"}}, Limit: 1}}); err == nil {
		t.Error("MultiSearch accepted a source with no visibility rule")
	}
}

func TestIndexUnindexFlushAndPingUseTheirScopedKeys(t *testing.T) {
	var calls []string
	var imported []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.RequestURI()+" "+r.Header.Get("X-TYPESENSE-API-KEY"))
		if strings.Contains(r.URL.Path, "/import") {
			imported, _ = io.ReadAll(r.Body)
			_, _ = fmt.Fprintln(w, `{"success":true}`)
			_, _ = fmt.Fprintln(w, `{"success":true}`)
			return
		}
		if r.URL.Path == "/health" {
			_, _ = fmt.Fprint(w, `{"ok":true}`)
		}
	}))
	defer server.Close()
	engine, _ := typesense.New(search.TypesenseConfig{Host: server.URL, SearchAPIKey: "read", WriteAPIKey: "write"}, "tenant")
	if err := engine.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := engine.Index(context.Background(), []search.Document{
		{Index: "workers", Key: "1", Fields: map[string]any{"name": "Ada"}},
		{Index: "workers", Key: "2", Fields: map[string]any{"name": "Lin"}},
	}); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(strings.NewReader(string(imported)))
	for _, id := range []string{"1", "2"} {
		if !scanner.Scan() {
			t.Fatalf("missing imported document %s", id)
		}
		var doc map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &doc); err != nil || doc["id"] != id {
			t.Errorf("imported document = %s, %v", scanner.Text(), err)
		}
	}
	if err := engine.Unindex(context.Background(), "workers", []string{"1", "2"}); err != nil {
		t.Fatal(err)
	}
	if err := engine.Unindex(context.Background(), "workers", nil); err != nil {
		t.Fatal(err)
	}
	if err := engine.Flush(context.Background(), "workers"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 4 || !strings.Contains(calls[0], "read") || !strings.Contains(calls[1], "write") || !strings.Contains(calls[2], "filter_by=") || !strings.Contains(calls[3], "truncate=true") {
		t.Fatalf("API calls = %v", calls)
	}
}

func TestIndexReportsUnsupportedInputAndImportFailures(t *testing.T) {
	searchOnly, _ := typesense.New(search.TypesenseConfig{Host: "http://localhost:8108", SearchAPIKey: "read"}, "")
	if err := searchOnly.Index(context.Background(), []search.Document{{Index: "workers", Key: "1"}}); err == nil {
		t.Fatal("Index succeeded without a write key")
	}
	if err := searchOnly.Unindex(context.Background(), "bad collection", []string{"1"}); err == nil {
		t.Fatal("Unindex accepted a collection without a write key")
	}
	if err := searchOnly.Flush(context.Background(), "workers"); err == nil {
		t.Fatal("Flush succeeded without a collection prefix")
	}
	engine, _ := typesense.New(search.TypesenseConfig{Host: "http://localhost:8108", SearchAPIKey: "read", WriteAPIKey: "write"}, "")
	for _, docs := range [][]search.Document{
		{{Index: "bad collection", Key: "1"}},
		{{Index: "workers", Key: "bad key"}},
	} {
		if err := engine.Index(context.Background(), docs); err == nil {
			t.Errorf("Index accepted invalid document identity %+v", docs)
		}
	}
	for _, body := range []string{"not-json\n", `{"success":false,"error":"rejected"}` + "\n", `{"success":true}` + "\n"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, body) }))
		engine, _ := typesense.New(search.TypesenseConfig{Host: server.URL, SearchAPIKey: "read", WriteAPIKey: "write"}, "")
		err := engine.Index(context.Background(), []search.Document{{Index: "workers", Key: "1", Fields: map[string]any{"name": "A"}}, {Index: "workers", Key: "2"}})
		server.Close()
		if err == nil {
			t.Errorf("Index accepted import response %q", body)
		}
	}
}

func TestHybridSearchMapsHitsAndValidatesCapability(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"results":[{"found":2,"hits":[{"document":{"id":"5","name":"Ada"},"vector_distance":0.05}]}]}`)
	}))
	defer server.Close()
	engine, _ := typesense.New(search.TypesenseConfig{Host: server.URL, SearchAPIKey: "read"}, "")
	result, err := engine.HybridSearch(context.Background(), search.SearchRequest{
		Source: typesense.Source{Collection: "workers", QueryBy: []string{"name"}, VectorField: "embedding", Title: "name", AtIndexTime: true},
		Text:   "Ada", Limit: 1,
	})
	if err != nil || len(result.Hits) != 1 || !result.More || result.Hits[0].Key != "5" || result.Hits[0].VectorDistance == nil || *result.Hits[0].VectorDistance != 0.05 {
		t.Fatalf("hybrid result = %+v, %v", result, err)
	}
	if _, err := engine.HybridSearch(context.Background(), search.SearchRequest{Source: typesense.Source{Collection: "workers", QueryBy: []string{"name"}, AtIndexTime: true}, Limit: 1}); err == nil {
		t.Error("HybridSearch accepted a source without vectors")
	}
	if _, err := engine.HybridSearch(context.Background(), search.SearchRequest{Source: typesense.Source{Collection: "workers", QueryBy: []string{"name"}, VectorField: "embedding", AtIndexTime: true}, Limit: 0}); err == nil {
		t.Error("HybridSearch accepted an invalid page size")
	}
}

// A fresh Typesense has no collections and refuses a write to one it does
// not have. A collection with a configured schema is created on that refusal,
// named with the prefix, and the batch sent again; one created by another
// writer in between is not an error.
func TestIndexCreatesAMissingCollectionFromItsSchema(t *testing.T) {
	for _, raced := range []bool{false, true} {
		var calls []string
		var created map[string]any
		exists := false
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls = append(calls, r.Method+" "+r.URL.Path)
			switch {
			case r.URL.Path == "/collections":
				_ = json.NewDecoder(r.Body).Decode(&created)
				exists = true
				if raced {
					w.WriteHeader(http.StatusConflict)
					_, _ = fmt.Fprint(w, `{"message":"A collection with name tenant_workers already exists."}`)
				}
			case !exists:
				w.WriteHeader(http.StatusNotFound)
				_, _ = fmt.Fprint(w, `{"message":"Not Found"}`)
			default:
				_, _ = fmt.Fprintln(w, `{"success":true}`)
			}
		}))
		engine, err := typesense.New(search.TypesenseConfig{Host: server.URL, SearchAPIKey: "read", WriteAPIKey: "write",
			Collections: map[string]json.RawMessage{"workers": json.RawMessage(`{"fields":[{"name":"name","type":"string"}]}`)}}, "tenant")
		if err != nil {
			t.Fatal(err)
		}
		if err := engine.Index(context.Background(), []search.Document{{Index: "workers", Key: "1", Fields: map[string]any{"name": "Ada"}}}); err != nil {
			t.Fatalf("raced=%v: %v", raced, err)
		}
		server.Close()
		want := []string{"POST /collections/tenant_workers/documents/import", "POST /collections", "POST /collections/tenant_workers/documents/import"}
		if fmt.Sprint(calls) != fmt.Sprint(want) {
			t.Fatalf("raced=%v: calls = %v, want %v", raced, calls, want)
		}
		if created["name"] != "tenant_workers" || created["fields"] == nil {
			t.Fatalf("created = %v, want the schema named tenant_workers", created)
		}
	}

	// Without a schema there is nothing to create it from, so the refusal
	// stands.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"message":"Not Found"}`)
	}))
	defer server.Close()
	engine, _ := typesense.New(search.TypesenseConfig{Host: server.URL, SearchAPIKey: "read", WriteAPIKey: "write"}, "tenant")
	if err := engine.Index(context.Background(), []search.Document{{Index: "workers", Key: "1"}}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("an unknown collection: err = %v, want Typesense's 404", err)
	}

	for _, schema := range []string{`[]`, `{"fields":"name"}`} {
		if _, err := typesense.New(search.TypesenseConfig{Host: "http://localhost:8108", SearchAPIKey: "read",
			Collections: map[string]json.RawMessage{"workers": json.RawMessage(schema)}}, ""); err == nil {
			t.Errorf("New accepted the schema %s", schema)
		}
	}
}
