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
	return serveWith(t, opts, request, func(w http.ResponseWriter) { w.WriteHeader(http.StatusUnprocessableEntity) })
}

// serveWith is serve with the handler's answer written by respond.
func serveWith(t *testing.T, opts provider.MiddlewareOptions, request *http.Request, respond func(http.ResponseWriter)) ([]observe.Entry, string) {
	t.Helper()
	recorder, store := newRecorder(t)
	var read string
	handler := provider.MiddlewareWith(recorder, opts)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		read = string(body)
		recorder.Record(r.Context(), observe.Entry{Kind: observe.KindQuery, Summary: "SELECT 1"})
		respond(w)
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

func answer(status int, contentType, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func jsonRequest(path, body string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	return request
}

// A failed request keeps what it answered, which is usually the only thing
// that says why: JSON with its secrets withheld, and plain text as it was.
func TestAFailedRequestKeepsItsResponseBody(t *testing.T) {
	opts := provider.MiddlewareOptions{Bodies: true}

	entries, _ := serveWith(t, opts, jsonRequest("/posts", `{"title":"x"}`),
		answer(http.StatusBadRequest, "application/json", `{"message":"unknown field \"title\"","token":"s3cret"}`))
	response, _ := requestPayload(t, entries)["response_body"].(map[string]any)
	if response["message"] != `unknown field "title"` || response["token"] != observe.Redacted {
		t.Fatalf("response_body = %v, want the message kept and the token withheld", response)
	}

	entries, _ = serveWith(t, opts, jsonRequest("/posts", `{}`),
		answer(http.StatusBadRequest, "text/plain; charset=utf-8", "Request body contains unknown field \"next_step\"\n"))
	if got := requestPayload(t, entries)["response_body"]; got != "Request body contains unknown field \"next_step\"\n" {
		t.Fatalf("response_body = %#v, want the plain text", got)
	}

	entries, _ = serveWith(t, opts, jsonRequest("/posts", `{}`), answer(http.StatusNotFound, "text/html", "<html>not found</html>"))
	payload := requestPayload(t, entries)
	if payload["response_body"] != nil || !strings.Contains(payload["response_body_note"].(string), "text/html") {
		t.Fatalf("an HTML page was recorded: %v", payload)
	}

	opts.MaxBodyBytes = 32
	entries, _ = serveWith(t, opts, jsonRequest("/posts", `{}`),
		answer(http.StatusBadRequest, "application/json", `{"message":"`+strings.Repeat("x", 100)+`"}`))
	if payload := requestPayload(t, entries); payload["response_body"] != nil || !strings.Contains(payload["response_body_note"].(string), "longer than 32 bytes") {
		t.Fatalf("a cut-off response was recorded: %v", payload)
	}
}

// A request that succeeded keeps its own body when bodies are on, but not
// what it answered: that is the page or the record, and it is large.
func TestASuccessfulResponseBodyIsNotRecorded(t *testing.T) {
	entries, _ := serveWith(t, provider.MiddlewareOptions{Bodies: true}, jsonRequest("/posts", `{"title":"x"}`),
		answer(http.StatusOK, "application/json", `{"id":1}`))
	payload := requestPayload(t, entries)
	if payload["body"] == nil {
		t.Fatalf("the request body was not recorded: %v", payload)
	}
	if payload["response_body"] != nil || payload["response_body_note"] != nil {
		t.Fatalf("a successful response was recorded: %v", payload)
	}
}

// FailedBodies records both bodies for a request that failed and neither
// for one that did not, which is what production does by default.
func TestFailedBodiesRecordsOnlyAFailedRequest(t *testing.T) {
	opts := provider.MiddlewareOptions{FailedBodies: true}

	entries, read := serveWith(t, opts, jsonRequest("/posts", `{"title":"x"}`), answer(http.StatusOK, "application/json", `{"id":1}`))
	if read != `{"title":"x"}` {
		t.Fatalf("the handler read %q", read)
	}
	if payload := requestPayload(t, entries); payload["body"] != nil || payload["response_body"] != nil {
		t.Fatalf("a successful request's bodies were recorded: %v", payload)
	}

	entries, _ = serveWith(t, opts, jsonRequest("/posts", `{"title":"x","password":"hunter2"}`),
		answer(http.StatusBadRequest, "application/json", `{"message":"no"}`))
	payload := requestPayload(t, entries)
	body, _ := payload["body"].(map[string]any)
	if body["title"] != "x" || body["password"] != observe.Redacted {
		t.Fatalf("body = %v, want it recorded without its password", body)
	}
	if response, _ := payload["response_body"].(map[string]any); response["message"] != "no" {
		t.Fatalf("response_body = %v", payload["response_body"])
	}
}

func first(entries []observe.Entry, _ string) []observe.Entry { return entries }

// bareWriter is a ResponseWriter that, as net/http's own does, sniffs a
// missing Content-Type on the wire and leaves the header map without one.
// httptest's recorder writes the sniffed type into the map, which would hide
// exactly the case under test.
type bareWriter struct {
	header http.Header
	status int
}

func (w *bareWriter) Header() http.Header         { return w.header }
func (w *bareWriter) WriteHeader(status int)      { w.status = status }
func (w *bareWriter) Write(b []byte) (int, error) { return len(b), nil }

// A response that names no Content-Type is read as net/http would send it,
// so a plain-text error written without a header is still recorded.
func TestAResponseWithoutAContentTypeIsSniffed(t *testing.T) {
	recorder, store := newRecorder(t)
	handler := provider.MiddlewareWith(recorder, provider.MiddlewareOptions{Bodies: true})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "http: request body too large")
	}))
	handler.ServeHTTP(&bareWriter{header: http.Header{}}, jsonRequest("/sessions", `{}`))
	if err := recorder.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Entries(context.Background(), observe.Query{})
	if err != nil {
		t.Fatal(err)
	}
	if got := requestPayload(t, entries)["response_body"]; got != "http: request body too large" {
		t.Fatalf("response_body = %#v, want the text the client was sent", got)
	}
}
