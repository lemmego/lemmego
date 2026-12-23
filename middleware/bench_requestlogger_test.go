package middleware

// What RequestLogger costs a request when its lines are written and when the
// level drops them:
//
//	go test -run XXX -bench BenchmarkRequestLogger -benchmem ./middleware

import (
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

type discardWriter struct{ header http.Header }

func (d *discardWriter) Header() http.Header         { return d.header }
func (d *discardWriter) Write(p []byte) (int, error) { return len(p), nil }
func (d *discardWriter) WriteHeader(int)             {}

func benchmarkRequestLogger(b *testing.B, level slog.Level) {
	previous, previousOutput, previousFlags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: level})))
	b.Cleanup(func() {
		slog.SetDefault(previous)
		log.SetOutput(previousOutput)
		log.SetFlags(previousFlags)
	})
	handler := RequestLogger()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	w := &discardWriter{header: http.Header{}}
	r := httptest.NewRequest(http.MethodGet, "/items?page=2", nil)
	b.ReportAllocs()
	for b.Loop() {
		handler.ServeHTTP(w, r)
	}
}

func BenchmarkRequestLoggerAtWarn(b *testing.B) { benchmarkRequestLogger(b, slog.LevelWarn) }
func BenchmarkRequestLoggerAtInfo(b *testing.B) { benchmarkRequestLogger(b, slog.LevelInfo) }
