package orm_test

import (
	"context"
	"testing"

	"lemmego.org/orm"
)

// A Find through orm.Model[T]() with the connection in a context derived
// with orm.WithConnection, against BenchmarkReadFind's explicit
// db.Model[T](). The same Find with the connection in a request's *app.Ctx
// is BenchmarkReadFindAmbientCtx in lemmego.org/connectors/orm, so that this
// package's test binary does not link the framework.
//
//	go test -run XXX -bench 'BenchmarkReadFind' -benchmem -count 8 .

func BenchmarkReadFindAmbientDerived(b *testing.B) {
	db := openBenchDB(b)
	ctx := orm.WithConnection(context.Background(), db)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		if _, err := orm.Model[benchItem]().Find(ctx, int64(i%benchRows+1)); err != nil {
			b.Fatal(err)
		}
	}
}
