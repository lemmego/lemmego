// Package ctxkey declares the context key a *app.Ctx answers from a field of
// its own, as app.CtxKey.
//
// It is a leaf package, importing nothing and outside lemmego.org/app, so a
// package that must not link the framework — the ORM, which resolves its
// connection from a context on every query — can declare a key that a
// request's *app.Ctx still answers in constant time. Everything else names the type app.CtxKey and creates one with
// app.NewCtxKey; the two are the same type.
package ctxkey

// Key is a context key whose value a *app.Ctx keeps in a field of its own.
// Keys compare by pointer, so two packages cannot collide however they name
// theirs. See app.CtxKey.
type Key struct{ name string }

// New returns a new key; the name is for printing only.
func New(name string) *Key { return &Key{name: name} }

// String returns the key's name.
func (k *Key) String() string { return "app.CtxKey(" + k.name + ")" }
