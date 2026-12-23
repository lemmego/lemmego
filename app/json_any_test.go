package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func jsonResponse(t *testing.T, status int, body any) (*httptest.ResponseRecorder, error) {
	t.Helper()
	w := httptest.NewRecorder()
	c := &ctx{writer: w, request: httptest.NewRequest(http.MethodGet, "/", nil)}
	if status != 0 {
		c.SetStatus(status)
	}
	return w, c.JSON(body)
}

// JSON takes whatever encoding/json encodes, not only a map, so a handler
// can answer with a struct or a slice without copying it into one.
func TestJSONTakesAnyValue(t *testing.T) {
	type post struct {
		ID    int    `json:"id"`
		Title string `json:"title"`
	}
	for _, tc := range []struct {
		name   string
		status int
		body   any
		want   string
	}{
		{"a map, as before", 0, M{"ok": true, "n": 2}, `{"n":2,"ok":true}`},
		{"a plain map", 0, map[string]any{"ok": true}, `{"ok":true}`},
		{"a struct", http.StatusCreated, post{ID: 7, Title: "Hi"}, `{"id":7,"title":"Hi"}`},
		{"a pointer to a struct", 0, &post{ID: 8}, `{"id":8,"title":""}`},
		{"a slice", 0, []post{{ID: 1}, {ID: 2}}, `[{"id":1,"title":""},{"id":2,"title":""}]`},
		{"an empty slice", 0, []int{}, `[]`},
		{"a nil map", 0, M(nil), `null`},
		{"nil", 0, nil, `null`},
		{"a string", 0, "plain", `"plain"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, err := jsonResponse(t, tc.status, tc.body)
			if err != nil {
				t.Fatal(err)
			}
			wantStatus := tc.status
			if wantStatus == 0 {
				wantStatus = http.StatusOK
			}
			if w.Code != wantStatus || w.Body.String() != tc.want || w.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("status=%d type=%q body=%s", w.Code, w.Header().Get("Content-Type"), w.Body.String())
			}
		})
	}
}

// A value encoding/json refuses is an error, and nothing is written.
func TestJSONReturnsTheEncodingError(t *testing.T) {
	w, err := jsonResponse(t, 0, map[string]any{"ch": make(chan int)})
	if err == nil {
		t.Fatal("encoding a channel did not fail")
	}
	if w.Body.Len() != 0 || w.Header().Get("Content-Type") != "" {
		t.Fatalf("a failed encoding wrote %q with type %q", w.Body.String(), w.Header().Get("Content-Type"))
	}
}
