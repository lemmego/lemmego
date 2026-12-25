package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type coverageTranslator struct{ messages map[string]string }

func (t coverageTranslator) Get(key string, repl ...map[string]any) string {
	value := t.messages[key]
	if len(repl) > 0 {
		return Interpolate(value, repl[0])
	}
	return value
}
func (t coverageTranslator) Choice(key string, _ int, repl ...map[string]any) string {
	return t.Get(key, repl...)
}
func (t coverageTranslator) Has(key string) bool { _, ok := t.messages[key]; return ok }

func TestTranslatorContextAndBuiltinMessageHelpers(t *testing.T) {
	translator := coverageTranslator{messages: map[string]string{"greeting": "Hello :name"}}
	ctx := ContextWithTranslator(context.Background(), translator)
	if got := TranslatorFromContext(ctx); got == nil || got.Get("greeting", map[string]any{"name": "Ada"}) != "Hello Ada" {
		t.Fatalf("translator from context = %v", got)
	}
	if TranslatorFromContext(nil) != nil || ContextWithTranslator(nil, nil) != nil {
		t.Fatal("nil translator/context should remain nil")
	}
	unchanged := context.Background()
	if ContextWithTranslator(unchanged, nil) != unchanged {
		t.Fatal("nil translator should leave the context unchanged")
	}

	messages := BuiltinValidationMessages()
	if len(messages) == 0 {
		t.Fatal("no builtin validation messages")
	}
	messages["required"] = "changed"
	if BuiltinValidationMessages()["required"] == "changed" {
		t.Fatal("BuiltinValidationMessages exposed its internal map")
	}
	if got := Interpolate(":name :missing :name", map[string]any{"name": "Ada"}); got != "Ada :missing Ada" {
		t.Fatalf("Interpolate = %q", got)
	}
}

// With no translator registered, c.T() is still a translator: it answers
// with the key, so a handler can call it unconditionally, and it has no
// messages, so the validator and the HTTP messages keep the framework's own
// English.
func TestTWithoutATranslatorAnswersWithTheKey(t *testing.T) {
	a := testErrorHandlerApp(t, false)
	a.Router().Get("/t", func(c Context) error {
		tr := c.T()
		v := c.Validator()
		v.Field("name", "").Required()
		return c.JSON(M{
			"get":    tr.Get("posts.title", map[string]any{"name": "Ada"}),
			"choice": tr.Choice("posts.count", 3),
			"has":    tr.Has("posts.title"),
			"rule":   v.ErrorsJSON()["name"],
		})
	})
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/t", nil)
	r.Header.Set("Accept", "application/json")
	mustServe(a).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	want := `{"choice":"posts.count","get":"posts.title","has":false,"rule":["This field is required"]}`
	if got := strings.TrimSpace(w.Body.String()); got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}
