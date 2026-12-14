package provider_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"lemmego.org/observe"
	"lemmego.org/observe/provider"
)

// serve sends one request through the middleware and returns the request
// entries recorded, and what the handler read of the body.
func serve(t *testing.T, opts provider.MiddlewareOptions, request *http.Request) ([]observe.Entry, string) {
	t.Helper()
	recorder, store := newRecorder(t)
	var read string
	handler := provider.MiddlewareWith(recorder, opts)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		read = string(body)
		recorder.Record(r.Context(), observe.Entry{Kind: observe.KindQuery, Summary: "SELECT 1"})
		w.WriteHeader(http.StatusUnprocessableEntity)
	}))
	handler.ServeHTTP(httptest.NewRecorder(), request)
	if err := recorder.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Entries(context.Background(), observe.Query{})
	if err != nil {
		t.Fatal(err)
	}
	return entries, read
}

func requestPayload(t *testing.T, entries []observe.Entry) map[string]any {
	t.Helper()
	for _, entry := range entries {
		if entry.Kind == observe.KindRequest {
			var payload map[string]any
			if err := json.Unmarshal(entry.Data, &payload); err != nil {
				t.Fatal(err)
			}
			return payload
		}
	}
	t.Fatal("no request entry was recorded")
	return nil
}

// An ignored path is recorded not at all, nor are its queries; one that is
// not on the list is recorded as before.
func TestAnIgnoredPathIsNotRecorded(t *testing.T) {
	opts := provider.MiddlewareOptions{Ignore: []string{"/readyz", "/observe/*"}}
	for _, path := range []string{"/readyz", "/observe/api/entries", "/observe/"} {
		if entries, _ := serve(t, opts, httptest.NewRequest(http.MethodGet, path, nil)); len(entries) != 0 {
			t.Errorf("%s: recorded %d entries, want none", path, len(entries))
		}
	}
	for _, path := range []string{"/readyz/deep", "/observer", "/posts"} {
		if entries, _ := serve(t, opts, httptest.NewRequest(http.MethodGet, path, nil)); len(entries) != 2 {
			t.Errorf("%s: recorded %d entries, want the request and its query", path, len(entries))
		}
	}
}

// A request is tagged with its status class, so every client error is one
// filter.
func TestARequestIsTaggedWithItsStatusClass(t *testing.T) {
	entries, _ := serve(t, provider.MiddlewareOptions{}, httptest.NewRequest(http.MethodPost, "/posts", nil))
	for _, entry := range entries {
		if entry.Kind == observe.KindRequest {
			for _, want := range []string{"method:POST", "status:422", "status:4xx"} {
				if !slices.Contains(entry.Tags, want) {
					t.Errorf("tags = %q, want %q", entry.Tags, want)
				}
			}
		}
	}
}

// A JSON or form body is recorded with its secrets withheld at any depth,
// and the handler still reads all of it.
func TestARequestBodyIsRecordedWithoutItsSecrets(t *testing.T) {
	opts := provider.MiddlewareOptions{Bodies: true}

	sent := `{"email":"ada@example.com","password":"hunter2","users":[{"name":"Lin","api_token":"t0k"}]}`
	request := httptest.NewRequest(http.MethodPost, "/signup", strings.NewReader(sent))
	request.Header.Set("Content-Type", "application/json; charset=utf-8")
	entries, read := serve(t, opts, request)
	if read != sent {
		t.Fatalf("the handler read %q, want the whole body", read)
	}
	body, _ := requestPayload(t, entries)["body"].(map[string]any)
	if body["email"] != "ada@example.com" || body["password"] != observe.Redacted {
		t.Fatalf("body = %v, want the email kept and the password withheld", body)
	}
	if user := body["users"].([]any)[0].(map[string]any); user["api_token"] != observe.Redacted || user["name"] != "Lin" {
		t.Fatalf("a secret inside a list was recorded: %v", user)
	}
	if strings.Contains(string(entries[0].Data)+string(entries[1].Data), "hunter2") {
		t.Fatal("the password reached the store")
	}

	request = httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("email=ada%40example.com&password=hunter2"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	entries, _ = serve(t, opts, request)
	if body, _ := requestPayload(t, entries)["body"].(map[string]any); body["email"] != "ada@example.com" || body["password"] != observe.Redacted {
		t.Fatalf("form body = %v", body)
	}
}

// A body is left alone when it is not JSON or a form, when it is too long to
// parse whole, and when bodies are off.
func TestABodyIsNotRecordedWhenItCannotBeRedacted(t *testing.T) {
	upload := httptest.NewRequest(http.MethodPost, "/avatar", strings.NewReader("--x\r\n"))
	upload.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	if payload := requestPayload(t, first(serve(t, provider.MiddlewareOptions{Bodies: true}, upload))); payload["body"] != nil || payload["body_note"] != nil {
		t.Errorf("a multipart body was read: %v", payload)
	}

	long := `{"password":"` + strings.Repeat("x", 100) + `"}`
	request := httptest.NewRequest(http.MethodPost, "/signup", strings.NewReader(long))
	request.Header.Set("Content-Type", "application/json")
	entries, read := serve(t, provider.MiddlewareOptions{Bodies: true, MaxBodyBytes: 32}, request)
	if read != long {
		t.Fatalf("the handler read %d bytes of a long body, want all %d", len(read), len(long))
	}
	payload := requestPayload(t, entries)
	if payload["body"] != nil || !strings.Contains(payload["body_note"].(string), "longer than 32 bytes") {
		t.Errorf("a cut-off body was recorded: %v", payload)
	}

	request = httptest.NewRequest(http.MethodPost, "/signup", strings.NewReader(`{"email":"ada@example.com"}`))
	request.Header.Set("Content-Type", "application/json")
	if payload := requestPayload(t, first(serve(t, provider.MiddlewareOptions{}, request))); payload["body"] != nil {
		t.Errorf("a body was recorded with bodies off: %v", payload)
	}
}

func first(entries []observe.Entry, _ string) []observe.Entry { return entries }
