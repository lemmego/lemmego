package apptest

import (
	"testing"

	"lemmego.org/app"
)

type greeting string

// A test reads the container the way a handler does, without reaching for
// the App first.
func TestServicesIsTheBootedContainer(t *testing.T) {
	a := New(t, WithProviders(app.ProviderFunc(func(p *app.ProviderContext) error {
		return p.Register[greeting]("hello")
	})))

	if got := a.Services().Get[greeting](); got != "hello" {
		t.Fatalf("Services().Get[greeting]() = %q, want %q", got, "hello")
	}
	if _, ok := a.Services().Lookup[int](); ok {
		t.Fatal("Services().Lookup[int]() found a service nothing registered")
	}
}
