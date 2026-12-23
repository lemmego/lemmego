package app_test

// What a handler's calls on its Context cost:
//
//	go test -run XXX -bench BenchmarkContextCalls -benchmem ./app
//
// It uses only API older than v0.5.0, so the same file measures a release
// where Context was an interface.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/app"
)

var sink int

func BenchmarkContextCalls(b *testing.B) {
	r := httptest.NewRequest(http.MethodGet, "/posts/7?page=2", nil)
	r.Header.Set("Accept", "application/json")
	r = r.WithContext(context.WithValue(r.Context(), "user", "ada")) //nolint:staticcheck // app keys its values by string
	c := app.NewContext(nil, httptest.NewRecorder(), r)
	b.ReportAllocs()
	for b.Loop() {
		n := 0
		if c.WantsJSON() {
			n++
		}
		if c.IsReading() {
			n++
		}
		if c.Get("user") != nil {
			n++
		}
		n += len(c.Header("Accept")) + len(c.Query("page")) + c.Status() + len(c.Referer())
		if c.App() == nil {
			n++
		}
		sink += n
	}
}
