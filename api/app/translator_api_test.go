package app

import (
	"context"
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
