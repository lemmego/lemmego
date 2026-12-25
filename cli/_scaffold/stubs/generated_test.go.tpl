package bootstrap_test

import (
	"testing"

	"lemmego.org/codegen"
	"lemmego.org/codegen/generators"
)

// The *_gen.go files `lemmego generate` writes are committed, so a stale one
// — a type changed and nobody regenerated — would build and be wrong. This
// regenerates every one in memory and fails on a difference, naming the
// command that fixes it, so `go test ./...` catches what
// `lemmego generate --check` does in CI.
func TestGeneratedFilesFresh(t *testing.T) {
	p, err := codegen.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	if err := codegen.Check(p, generators.All()...); err != nil {
		t.Fatal(err)
	}
}
