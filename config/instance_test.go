package config

import (
	"context"
	"testing"
	"time"
)

func TestNewCopiesItsInitialMaps(t *testing.T) {
	initial := M{"app": M{"name": "first"}}
	c := New(initial, M{"debug": true})
	initial["app"].(M)["name"] = "changed"

	if got := c.String("app.name"); got != "first" {
		t.Fatalf("New aliased its initial map: app.name = %q", got)
	}
	if !c.Bool("debug") {
		t.Fatal("New dropped the second initial map")
	}
}

func TestTypedReadersFollowTheAccessorRules(t *testing.T) {
	c := New(M{
		"app":     M{"name": "demo", "port": 8080, "debug": true},
		"session": map[string]any{"lifetime": 2 * time.Hour},
	})

	if got := c.String("app.name"); got != "demo" {
		t.Fatalf("String = %q", got)
	}
	if got := c.Int("app.port"); got != 8080 {
		t.Fatalf("Int = %d", got)
	}
	if !c.Bool("app.debug") {
		t.Fatal("Bool = false")
	}
	if got := c.Duration("session.lifetime"); got != 2*time.Hour {
		t.Fatalf("Duration = %s", got)
	}
	// Absent, and present with the wrong type, both take the fallback.
	if got := c.String("app.missing", "fallback"); got != "fallback" {
		t.Fatalf("String fallback = %q", got)
	}
	if got := c.Int("app.name", 7); got != 7 {
		t.Fatalf("Int on a string = %d, want the fallback", got)
	}
	if got := c.Bool("nowhere.at.all"); got {
		t.Fatal("Bool on an absent key should be false")
	}
}

func TestSectionReturnsANestedMapOrAnEmptyOne(t *testing.T) {
	c := New(M{"app": M{"name": "demo"}, "plain": map[string]any{"k": "v"}, "scalar": 1})

	if got := c.Section("app").String("name"); got != "demo" {
		t.Fatalf("Section(app).String(name) = %q", got)
	}
	if got := c.Section("plain").String("k"); got != "v" {
		t.Fatalf("Section over map[string]any = %q", got)
	}
	if section := c.Section("scalar"); section == nil || len(section) != 0 {
		t.Fatalf("Section over a scalar = %#v, want an empty M", section)
	}
	if section := c.Section("absent"); section == nil {
		t.Fatal("Section over an absent key returned nil")
	}
}

func TestLookupTellsAbsentFromZero(t *testing.T) {
	c := New(M{"app": M{"debug": false}})
	if value, ok := c.Lookup("app.debug"); !ok || value != false {
		t.Fatalf("Lookup(app.debug) = %v, %v", value, ok)
	}
	if _, ok := c.Lookup("app.name"); ok {
		t.Fatal("Lookup reported an absent key as present")
	}
}

func TestCloneIsDeep(t *testing.T) {
	original := M{"sql": M{"connections": M{"main": M{"database": "app"}}}}
	clone := original.Clone()
	clone["sql"].(M)["connections"].(M)["main"].(M)["database"] = "scratch"

	if got := original["sql"].(M)["connections"].(M)["main"].(M)["database"]; got != "app" {
		t.Fatalf("Clone shared a nested map: original now holds %v", got)
	}
	if M(nil).Clone() != nil {
		t.Fatal("Clone of nil should be nil")
	}
}

func TestFromContextReturnsTheConfigurationPutThere(t *testing.T) {
	first := New(M{"app": M{"name": "first"}})
	second := New(M{"app": M{"name": "second"}})

	ctxFirst := NewContext(context.Background(), first)
	ctxSecond := NewContext(context.Background(), second)

	got, ok := FromContext(ctxFirst)
	if !ok || got.String("app.name") != "first" {
		t.Fatalf("FromContext(first) = %v, %v", got.String("app.name"), ok)
	}
	got, ok = FromContext(ctxSecond)
	if !ok || got.String("app.name") != "second" {
		t.Fatalf("FromContext(second) = %v, %v", got.String("app.name"), ok)
	}
}

func TestFromContextWithoutAConfigurationIsEmptyNotNil(t *testing.T) {
	for name, ctx := range map[string]context.Context{
		"background": context.Background(),
		"nil":        nil,
	} {
		got, ok := FromContext(ctx)
		if ok {
			t.Fatalf("%s: FromContext reported a configuration", name)
		}
		if got == nil {
			t.Fatalf("%s: FromContext returned nil", name)
		}
		if got.String("app.name", "fallback") != "fallback" {
			t.Fatalf("%s: the empty configuration did not take the fallback", name)
		}
	}
	if ctx := NewContext(context.Background(), nil); ctx == nil {
		t.Fatal("NewContext(nil configuration) lost the context")
	}
}
