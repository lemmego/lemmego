// Benchmarks for rendering a page: a layout, a page that fills its content
// block, a partial, a loop, {{ csrf }} and escaped data — the shape of a
// typical server-rendered page.
//
//	go test -run XXX -bench BenchmarkRender -benchmem -count 6 ./res
//
// They use only API older than v0.5.0, so the same file runs against an
// older release for a before-and-after comparison.

package res

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"lemmego.org/app"
)

func loadBenchTemplates(b *testing.B) {
	b.Helper()
	dir := b.TempDir()
	files := map[string]string{
		"base.layout.gohtml": `{{ define "base" }}<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>{{ .title }}</title>{{ block "css" . }}{{ end }}</head>
<body>{{ template "nav" . }}{{ block "content" . }}{{ end }}{{ block "js" . }}{{ end }}</body></html>{{ end }}`,
		"nav.partial.gohtml": `{{ define "nav" }}<nav><a href="/">Home</a> <a href="/items?q={{ .query }}">Items</a></nav>{{ end }}`,
		"items.page.gohtml": `{{ template "base" . }}{{ define "content" }}<h1>{{ .title }}</h1>
<form method="post" action="/items">{{ csrf }}<input name="q" value="{{ .query }}"></form>
<ul>{{ range .items }}<li data-id="{{ .ID }}">{{ .Name }}: {{ .Price }}</li>{{ end }}</ul>{{ end }}`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			b.Fatal(err)
		}
	}
	if err := LoadTemplates(dir); err != nil {
		b.Fatal(err)
	}
}

type benchItem struct {
	ID    int
	Name  string
	Price int
}

func benchData() map[string]any {
	items := make([]benchItem, 10)
	for i := range items {
		items[i] = benchItem{ID: i + 1, Name: fmt.Sprintf("Item <%d>", i+1), Price: i * 37}
	}
	return map[string]any{"title": "Items & more", "query": `a "quoted" query`, "items": items}
}

// benchContext is a request carrying values where middleware leaves them,
// built the way a test builds one. It has no application and so no session:
// Render's attempt to pop flashed errors logs, which benchmarks silence.
func benchContext(values map[string]any) app.Context {
	r := httptest.NewRequest(http.MethodGet, "/items", nil)
	ctx := r.Context()
	for key, value := range values {
		ctx = context.WithValue(ctx, key, value) //nolint:staticcheck // app keys its values by string
	}
	return app.NewContext(nil, httptest.NewRecorder(), r.WithContext(ctx))
}

func silenceLogs(b *testing.B) {
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	b.Cleanup(func() { slog.SetDefault(previous) })
}

func BenchmarkRenderPage(b *testing.B) {
	loadBenchTemplates(b)
	silenceLogs(b)
	ctx := benchContext(map[string]any{"_token": "tok-bench"})
	data := benchData()
	b.ReportAllocs()
	for b.Loop() {
		if err := NewTemplate(ctx, "items.page.gohtml").WithData(data).Render(io.Discard); err != nil {
			b.Fatal(err)
		}
	}
}

// Many requests at once, which is where cloning per render queued on
// html/template's namespace lock.
func BenchmarkRenderPageParallel(b *testing.B) {
	loadBenchTemplates(b)
	silenceLogs(b)
	data := benchData()
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		ctx := benchContext(map[string]any{"_token": "tok-bench"})
		for pb.Next() {
			if err := NewTemplate(ctx, "items.page.gohtml").WithData(data).Render(io.Discard); err != nil {
				b.Error(err)
				return
			}
		}
	})
}

// A render with a FuncMap of its own still clones per render.
func BenchmarkRenderPageWithFuncMap(b *testing.B) {
	loadBenchTemplates(b)
	silenceLogs(b)
	ctx := benchContext(map[string]any{"_token": "tok-bench"})
	data := benchData()
	funcs := map[string]any{"upper": func(s string) string { return s }}
	b.ReportAllocs()
	for b.Loop() {
		if err := NewTemplate(ctx, "items.page.gohtml").WithData(data).WithFuncMap(funcs).Render(io.Discard); err != nil {
			b.Fatal(err)
		}
	}
}
