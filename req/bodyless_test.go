package req

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A fetch() wrapper that sets application/json on every call sends it on GETs
// too. Decoding that empty body as JSON failed a request whose input was all
// in the query string; a request without a body binds from the query.
func TestABodylessJSONGetBindsFromTheQuery(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/?name=Sidekick&count=3", nil)
	r.Header.Set("Content-Type", "application/json")

	var input formInput
	if err := ParseInput(&formResponder{r: r, w: httptest.NewRecorder()}, &input); err != nil {
		t.Fatalf("ParseInput: %v", err)
	}
	if input.Name != "Sidekick" || input.Count != 3 {
		t.Fatalf("bound %+v, want the query's name and count", input)
	}
}

// The same for a POST that declared a zero length, as a bodyless fetch does.
func TestAnEmptyJSONPostBindsFromTheQuery(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/?name=Sidekick", http.NoBody)
	r.Header.Set("Content-Type", "application/json")
	r.ContentLength = 0

	var input formInput
	if err := ParseInput(&formResponder{r: r, w: httptest.NewRecorder()}, &input); err != nil {
		t.Fatalf("ParseInput: %v", err)
	}
	if input.Name != "Sidekick" {
		t.Fatalf("Name = %q, want the query's", input.Name)
	}
}

// A POST that does carry JSON is still decoded as JSON.
func TestAJSONPostWithABodyStillDecodesTheBody(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/?name=FromQuery", strings.NewReader(`{"name":"FromBody"}`))
	r.Header.Set("Content-Type", "application/json")

	var input formInput
	if err := ParseInput(&formResponder{r: r, w: httptest.NewRecorder()}, &input); err != nil {
		t.Fatalf("ParseInput: %v", err)
	}
	if input.Name != "FromBody" {
		t.Fatalf("Name = %q, want the body's", input.Name)
	}
}
