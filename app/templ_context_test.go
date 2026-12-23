package app

import (
	"testing"

	"github.com/a-h/templ"
)

// c.Templ(...) is what the docs site shows on four pages and what the templ
// presets in `lemmego new` generate. When Context was an interface, Templ was
// missing from it and that did not compile:
//
//	./main.go:12:11: c.Templ undefined (type app.Context has no field or
//	method Templ)
//
// This test is a compile guard: removing Templ from Ctx or from
// HttpResponder fails the build here rather than in somebody's project.
func TestTemplIsReachableFromAHandler(t *testing.T) {
	var handler Handler = func(c Context) error {
		var component templ.Component
		var responder HttpResponder = c
		_ = responder.Templ
		return c.Templ(component)
	}
	if handler == nil {
		t.Fatal("unreachable; the point of this test is that it compiles")
	}
}
