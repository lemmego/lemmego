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
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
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

func BenchmarkRenderPage(b *testing.B) {
	loadBenchTemplates(b)
	ctx := tokenContext{values: map[string]any{"_token": "tok-bench"}}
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
	data := benchData()
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		ctx := tokenContext{values: map[string]any{"_token": "tok-bench"}}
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
	ctx := tokenContext{values: map[string]any{"_token": "tok-bench"}}
	data := benchData()
	funcs := map[string]any{"upper": func(s string) string { return s }}
	b.ReportAllocs()
	for b.Loop() {
		if err := NewTemplate(ctx, "items.page.gohtml").WithData(data).WithFuncMap(funcs).Render(io.Discard); err != nil {
			b.Fatal(err)
		}
	}
}
