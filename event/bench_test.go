package event_test

import (
	"context"
	"testing"

	"lemmego.org/app"
	"lemmego.org/event"
)

type benchPostPublished struct{ PostID, AuthorID uint64 }

// BenchmarkDispatch is a typed dispatch to three listeners through an
// application's context, the counterpart of the string emitter's
// BenchmarkStringEventDispatch in package app.
func BenchmarkDispatch(b *testing.B) {
	a := app.Configure()
	for range 3 {
		event.Listen(a, func(context.Context, benchPostPublished) error { return nil })
	}
	ctx := app.ContextWithApp(context.Background(), a)
	e := benchPostPublished{PostID: 1, AuthorID: 2}
	b.ReportAllocs()
	for b.Loop() {
		if err := event.Dispatch(ctx, e); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkDispatchNoListeners is a dispatch nothing listens to.
func BenchmarkDispatchNoListeners(b *testing.B) {
	a := app.Configure()
	ctx := app.ContextWithApp(context.Background(), a)
	e := benchPostPublished{PostID: 1, AuthorID: 2}
	b.ReportAllocs()
	for b.Loop() {
		if err := event.Dispatch(ctx, e); err != nil {
			b.Fatal(err)
		}
	}
}
