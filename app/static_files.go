package app

import (
	"net/http"
	"strings"
)

// staticFiles serves a directory with the caching a deploy can live with.
//
// A missing file answers with Cache-Control: no-store. During a rolling
// deploy a page from the new release can name an asset only the new release
// has, and the request for it can land on the old one: a 404 for a moment.
// Cached, by a CDN or the browser, that moment lasted hours — a portal with
// no stylesheet while every other host on the same release was fine, since
// each host is its own cache key.
//
// A file under an assets/ directory is a bundler's content-hashed output,
// whose name changes whenever its content does, so it is cached for a year.
// rootIconFiles are served from public/ at the site's root, where browsers
// look for them unprompted.
var rootIconFiles = []string{"favicon.ico", "favicon.svg", "apple-touch-icon.png", "apple-touch-icon-precomposed.png"}

func staticFiles(prefix, dir string) http.Handler {
	files := http.StripPrefix(prefix, http.FileServer(http.Dir(dir)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hashed := strings.Contains(r.URL.Path, "/assets/")
		files.ServeHTTP(&cachingWriter{ResponseWriter: w, hashed: hashed}, r)
	})
}

type cachingWriter struct {
	http.ResponseWriter
	hashed bool
	wrote  bool
}

func (w *cachingWriter) WriteHeader(status int) {
	if !w.wrote {
		w.wrote = true
		switch {
		case status == http.StatusNotFound:
			w.Header().Set("Cache-Control", "no-store")
		case status == http.StatusOK && w.hashed:
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *cachingWriter) Write(body []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}
