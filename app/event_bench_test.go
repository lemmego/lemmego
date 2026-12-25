package app

import (
	"context"
	"testing"
)

type benchEventPayload struct{ PostID, AuthorID uint64 }

// BenchmarkStringEventDispatch is the string emitter with three listeners.
func BenchmarkStringEventDispatch(b *testing.B) {
	r := newEventRegistry()
	for range 3 {
		r.On("post.published", func(context.Context, any) error { return nil })
	}
	ctx := context.Background()
	p := &benchEventPayload{PostID: 1, AuthorID: 2}
	b.ReportAllocs()
	for b.Loop() {
		r.Dispatch(ctx, "post.published", p)
	}
}
