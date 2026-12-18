package req

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWantsMediaTypes(t *testing.T) {
	tests := []struct {
		name       string
		accept     string
		acceptMore string
		xhr        bool
		json       bool
		html       bool
		xml        bool
	}{
		{name: "API JSON", accept: "application/json", json: true},
		{name: "browser", accept: "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8", html: true, xml: true},
		{name: "quality values", accept: "application/json;q=0.2, text/html;q=0.9", html: true},
		{name: "json preferred by quality", accept: "text/html;q=0.5, application/json", json: true, html: true},
		{name: "zero quality", accept: "application/json;q=0, text/html", html: true},
		{name: "specific zero overrides wildcard", accept: "application/json;q=0, */*;q=0.8", html: true, xml: true},
		{name: "application wildcard", accept: "application/*", xml: true},
		{name: "text wildcard", accept: "text/*", html: true, xml: true},
		{name: "all wildcard", accept: "*/*", html: true, xml: true},
		{name: "all wildcard from an XHR", accept: "*/*", xhr: true, json: true, html: true, xml: true},
		{name: "inertia visit", accept: "text/html, application/xhtml+xml", xhr: true, html: true, xml: true},
		{name: "json then html", accept: "application/json, text/html", json: true, html: true},
		{name: "parameters", accept: "application/json; charset=utf-8; q=0.7", json: true},
		{name: "vendor suffix", accept: "application/vnd.api+json", json: true},
		{name: "multiple accept headers", accept: "text/plain", acceptMore: "application/xml", xml: true},
		{name: "malformed among valid", accept: "not-a-media-type, application/json; q=0.5", json: true},
		{name: "malformed quality", accept: "application/json;q=wat"},
		{name: "invalid quality range", accept: "text/html;q=1.1, application/xml;q=-0.1"},
		{name: "empty", accept: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.Header.Set("Accept", tt.accept)
			if tt.acceptMore != "" {
				r.Header.Add("Accept", tt.acceptMore)
			}
			if tt.xhr {
				r.Header.Set("X-Requested-With", "XMLHttpRequest")
			}

			if got := WantsJSON(r); got != tt.json {
				t.Errorf("WantsJSON() = %v, want %v", got, tt.json)
			}
			if got := WantsHTML(r); got != tt.html {
				t.Errorf("WantsHTML() = %v, want %v", got, tt.html)
			}
			if got := WantsXML(r); got != tt.xml {
				t.Errorf("WantsXML() = %v, want %v", got, tt.xml)
			}
		})
	}
}

func TestHasJSON(t *testing.T) {
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("Content-Type", "application/json")
	if !HasJSON(r) {
		t.Error("expected HasJSON true for application/json")
	}

	r2 := httptest.NewRequest("POST", "/", nil)
	r2.Header.Set("Content-Type", "text/plain")
	if HasJSON(r2) {
		t.Error("expected HasJSON false for text/plain")
	}
}

func TestHasFormData(t *testing.T) {
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("Content-Type", "multipart/form-data")
	if !HasMultiPart(r) {
		t.Error("expected HasMultiPart true for multipart/form-data")
	}
}

func TestHasFormURLEncoded(t *testing.T) {
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if !HasFormUrlEncoded(r) {
		t.Error("expected HasFormUrlEncoded true")
	}
}

func TestDecodeJSONBodyValid(t *testing.T) {
	type Input struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	body := bytes.NewBufferString(`{"name":"John","email":"john@test.com"}`)
	r := httptest.NewRequest("POST", "/", body)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	var input Input
	err := DecodeJSONBody(w, r, &input)
	if err != nil {
		t.Fatal(err)
	}
	if input.Name != "John" {
		t.Errorf("expected John, got %s", input.Name)
	}
}

func TestDecodeJSONBodyInvalid(t *testing.T) {
	r := httptest.NewRequest("POST", "/", bytes.NewBufferString(`{invalid json}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	var input map[string]any
	err := DecodeJSONBody(w, r, &input)
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
	var malformed *MalformedRequest
	if !strings.Contains(err.Error(), "malformed") && !strings.Contains(err.Error(), "badly") {
		t.Logf("got error: %v", err)
	}
	_ = malformed
}

// A field the input does not declare is ignored, as a form's or an XML
// body's is: a client sending one more field than the server reads is the
// ordinary case, and refusing it failed whole forms in production.
func TestDecodeJSONBodyIgnoresAnUnknownField(t *testing.T) {
	type Input struct {
		Name string `json:"name"`
	}
	r := httptest.NewRequest("POST", "/", bytes.NewBufferString(`{"name":"John","extra":"field"}`))
	r.Header.Set("Content-Type", "application/json")

	var input Input
	if err := DecodeJSONBody(httptest.NewRecorder(), r, &input); err != nil {
		t.Fatalf("an unknown field was refused: %v", err)
	}
	if input.Name != "John" {
		t.Fatalf("name = %q, want John", input.Name)
	}
}

type strictInput struct {
	Name string `json:"name"`
}

func (*strictInput) RejectUnknownFields() bool { return true }

// An input that asks to be strict still refuses one, with a 400 naming it.
func TestDecodeJSONBodyRefusesAnUnknownFieldWhenStrict(t *testing.T) {
	r := httptest.NewRequest("POST", "/", bytes.NewBufferString(`{"name":"John","extra":"field"}`))
	r.Header.Set("Content-Type", "application/json")

	var input strictInput
	err := DecodeJSONBody(httptest.NewRecorder(), r, &input)
	var malformed *MalformedRequest
	if !errors.As(err, &malformed) || malformed.Status != http.StatusBadRequest || !strings.Contains(malformed.Message, `"extra"`) {
		t.Fatalf("err = %v, want a 400 naming the unknown field", err)
	}
}

func TestDecodeJSONBodyEmpty(t *testing.T) {
	r := httptest.NewRequest("POST", "/", bytes.NewBufferString(``))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	var input map[string]any
	err := DecodeJSONBody(w, r, &input)
	if err == nil {
		t.Error("expected error for empty body")
	}
}

func TestParseInputJSON(t *testing.T) {
	type Input struct {
		Title string `json:"title"`
	}
	body := bytes.NewBufferString(`{"title":"hello"}`)
	r := httptest.NewRequest("POST", "/", body)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	mockCtx := &mockContext{r: r, w: w}
	var input Input
	err := ParseInput(mockCtx, &input)
	if err != nil {
		t.Fatal(err)
	}
	if input.Title != "hello" {
		t.Errorf("expected hello, got %s", input.Title)
	}
}

type mockContext struct {
	r *http.Request
	w http.ResponseWriter
}

func (m *mockContext) Request() *http.Request              { return m.r }
func (m *mockContext) ResponseWriter() http.ResponseWriter { return m.w }
func (m *mockContext) Get(key string) any                  { return nil }
func (m *mockContext) Set(key string, value any)           {}

func TestDecodeJSONBodyStrict(t *testing.T) {
	jsonStr := `{"valid": true}`
	r := httptest.NewRequest("POST", "/", bytes.NewBufferString(jsonStr))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	var result map[string]any
	err := DecodeJSONBody(w, r, &result)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(result)
	if !strings.Contains(string(b), "true") {
		t.Errorf("expected valid=true in result, got %s", b)
	}
}

// A body past the limit is refused with 413 and a message saying so, not a
// 400 carrying net/http's own wording.
func TestDecodeJSONBodyRefusesABodyPastTheLimitWith413(t *testing.T) {
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"`+strings.Repeat("x", 1<<20)+`"}`))
	r.Header.Set("Content-Type", "application/json")

	var input map[string]any
	err := DecodeJSONBody(httptest.NewRecorder(), r, &input)
	var malformed *MalformedRequest
	if !errors.As(err, &malformed) || malformed.Status != http.StatusRequestEntityTooLarge || malformed.Message != "Request body must not be larger than 1MB" {
		t.Fatalf("err = %#v, want a 413 saying the limit", err)
	}
}

type largeInput struct {
	Events []string `json:"events"`
}

func (*largeInput) MaxBodyBytes(context.Context) int64 { return 4 << 20 }

// An input that takes large bodies, such as a batch of recorded events, says
// how large; the limit for every other input stays where it was.
func TestAnInputRaisesItsOwnBodyLimit(t *testing.T) {
	body := `{"events":["` + strings.Repeat("x", 2<<20) + `"]}`
	r := httptest.NewRequest("POST", "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	var input largeInput
	if err := DecodeJSONBody(httptest.NewRecorder(), r, &input); err != nil {
		t.Fatalf("a 2 MiB body was refused by an input allowing 4 MiB: %v", err)
	}
	if len(input.Events) != 1 || len(input.Events[0]) != 2<<20 {
		t.Fatalf("decoded %d events", len(input.Events))
	}

	r = httptest.NewRequest("POST", "/", strings.NewReader(`{"events":["`+strings.Repeat("x", 5<<20)+`"]}`))
	r.Header.Set("Content-Type", "application/json")
	err := DecodeJSONBody(httptest.NewRecorder(), r, &input)
	var malformed *MalformedRequest
	if !errors.As(err, &malformed) || malformed.Status != http.StatusRequestEntityTooLarge || malformed.Message != "Request body must not be larger than 4MB" {
		t.Fatalf("err = %#v, want a 413 at the input's own limit", err)
	}
}

type limitKey struct{}

// settingInput takes its limit from the request's context, as an input
// reading the application's settings does.
type settingInput struct {
	Events []string `json:"events"`
}

func (*settingInput) MaxBodyBytes(ctx context.Context) int64 {
	limit, _ := ctx.Value(limitKey{}).(int64)
	return limit
}

// An input's limit can be a setting of the application the request belongs
// to, which it reads from the request's context; two applications in one
// process can then allow different sizes for the same input. A limit of
// zero keeps the default.
func TestAnInputReadsItsBodyLimitFromTheRequestContext(t *testing.T) {
	body := `{"events":["` + strings.Repeat("x", 2<<20) + `"]}`
	send := func(limit int64) error {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(context.WithValue(r.Context(), limitKey{}, limit))
		var input settingInput
		return DecodeJSONBody(httptest.NewRecorder(), r, &input)
	}
	if err := send(4 << 20); err != nil {
		t.Fatalf("a 2 MiB body was refused by a request allowing 4 MiB: %v", err)
	}
	var malformed *MalformedRequest
	if err := send(3 << 20 >> 1); !errors.As(err, &malformed) || malformed.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("err = %#v, want a 413 at the request's 1.5 MiB limit", err)
	}
	if err := send(0); !errors.As(err, &malformed) || malformed.Message != "Request body must not be larger than 1MB" {
		t.Fatalf("err = %#v, want the default 1MB limit when the setting is zero", err)
	}
}
