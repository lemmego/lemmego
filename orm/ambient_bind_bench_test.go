package orm

import (
	"context"
	"testing"
)

// What binding costs on its own, with no database: resolving the context's
// connection and attaching it to a query, against building the query on an
// explicit handle.
func BenchmarkBindExplicit(b *testing.B) {
	db := Open(nil, SQLite())
	b.ReportAllocs()
	for b.Loop() {
		q := db.Model[User]().Where(Eq("id", 1)).Limit(1)
		if _, err := q.bind(context.Background(), true); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBindAmbient(b *testing.B) {
	ctx := WithConnection(context.Background(), Open(nil, SQLite()))
	b.ReportAllocs()
	for b.Loop() {
		q := Model[User]().Where(Eq("id", 1)).Limit(1)
		if err := q.bindOwned(ctx, true); err != nil {
			b.Fatal(err)
		}
	}
}
