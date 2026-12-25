package orm_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/app"
	"lemmego.org/orm"
)

// A Find through orm.Model[T]() with the connection in a request's *app.Ctx
// (a field), and in a context derived with orm.WithConnection, against
// BenchmarkReadFind's explicit db.Model[T]().
//
//	go test -run XXX -bench 'BenchmarkReadFind' -benchmem -count 8 .

func BenchmarkReadFindAmbientCtx(b *testing.B) {
	db := openBenchDB(b)
	c := app.NewContext(nil, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	orm.UseConnection(c, db)
	benchmarkAmbientFind(b, c)
}

func BenchmarkReadFindAmbientDerived(b *testing.B) {
	db := openBenchDB(b)
	ctx := orm.WithConnection(context.Background(), db)
	benchmarkAmbientFind(b, ctx)
}

func benchmarkAmbientFind(b *testing.B, ctx context.Context) {
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		if _, err := orm.Model[benchItem]().Find(ctx, int64(i%benchRows+1)); err != nil {
			b.Fatal(err)
		}
	}
}
