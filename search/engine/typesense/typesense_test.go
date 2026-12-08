package typesense_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/search"
	"lemmego.org/search/engine/typesense"
)

func TestSemanticSearchReportsMoreAtCandidateWindowBoundary(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/multi_search" {
			t.Errorf("request = %s %s, want POST /multi_search", r.Method, r.URL.Path)
		}
		var request struct {
			Searches []struct {
				VectorQuery string `json:"vector_query"`
				Offset      int    `json:"offset"`
				Limit       int    `json:"limit"`
			} `json:"searches"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(request.Searches) != 1 {
			t.Errorf("search count = %d, want 1", len(request.Searches))
		} else if got := request.Searches[0].VectorQuery; got != "embedding:([], k:100)" {
			t.Errorf("vector query = %q, want candidate window of 100", got)
		}

		hits := make([]map[string]any, 10)
		for i := range hits {
			hits[i] = map[string]any{
				"document":        map[string]any{"id": i + 1, "title": "Worker"},
				"vector_distance": 0.1,
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []any{map[string]any{"found": 150, "hits": hits}},
		})
	}))
	defer server.Close()

	engine, err := typesense.New(search.TypesenseConfig{Host: server.URL, SearchAPIKey: "test"}, "")
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.SemanticSearch(context.Background(), search.SearchRequest{
		Source: typesense.Source{
			Collection: "workers", QueryBy: []string{"title"}, VectorField: "embedding", AtIndexTime: true,
		},
		Text: "worker", Limit: 10, Offset: 90,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.More {
		t.Fatal("More = false at the candidate-window boundary despite 150 total matches")
	}
}
