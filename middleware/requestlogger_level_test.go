package middleware

import (
	"bytes"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
)

// withSlog installs a default slog logger at level writing to out, as
// lemmego/log does, and puts the process-wide loggers back afterwards.
func withSlog(t testing.TB, level slog.Level, out io.Writer) {
	t.Helper()
	previous, previousOutput, previousFlags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: level})))
	t.Cleanup(func() {
		slog.SetDefault(previous)
		log.SetOutput(previousOutput)
		log.SetFlags(previousFlags)
	})
}

func serveLogged(t *testing.T, opts ...*LogOptions) *httptest.ResponseRecorder {
	t.Helper()
	handler := RequestLogger(opts...)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("made"))
	}))
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/posts?draft=1", nil)
	r.RemoteAddr = "192.0.2.7:4100"
	handler.ServeHTTP(w, r)
	return w
}

// Above Info, nothing is logged and the request is served as before.
func TestRequestLoggerWritesNothingAboveInfo(t *testing.T) {
	var out bytes.Buffer
	withSlog(t, slog.LevelWarn, &out)
	w := serveLogged(t, &LogOptions{Headers: true})
	if w.Code != http.StatusCreated || w.Body.String() != "made" {
		t.Fatalf("the request was not served: %d %q", w.Code, w.Body.String())
	}
	if out.Len() != 0 {
		t.Fatalf("logged at warn: %s", out.String())
	}
}

// Above Info nothing is built either: a request costs no allocation at all,
// where formatting both lines and dropping them cost eleven.
func TestRequestLoggerBuildsNothingAboveInfo(t *testing.T) {
	withSlog(t, slog.LevelWarn, io.Discard)
	handler := RequestLogger(&LogOptions{Headers: true})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	w := &discardWriter{header: http.Header{}}
	r := httptest.NewRequest(http.MethodGet, "/items?page=2", nil)
	if allocs := testing.AllocsPerRun(100, func() { handler.ServeHTTP(w, r) }); allocs != 0 {
		t.Fatalf("a request at warn allocated %v times", allocs)
	}
}

// At Info the lines are what they always were.
func TestRequestLoggerLinesAtInfo(t *testing.T) {
	var out bytes.Buffer
	withSlog(t, slog.LevelInfo, &out)
	serveLogged(t)
	want := regexp.MustCompile(`(?s)^time=\S+ level=INFO msg="\[POST\] <- /posts\?draft=1 192\.0\.2\.7:4100"\n` +
		`time=\S+ level=INFO msg="\[POST\] -> /posts 192\.0\.2\.7:4100 - 201 \| Completed in [^"]+"\n$`)
	if !want.MatchString(out.String()) {
		t.Fatalf("logged:\n%s", out.String())
	}
}

// A writer the application gave the log package itself writes every line,
// whatever slog's level: only slog's own bridge drops lines.
func TestRequestLoggerWritesToAnOutputTheApplicationSet(t *testing.T) {
	var slogOut, logOut bytes.Buffer
	withSlog(t, slog.LevelWarn, &slogOut)
	log.SetOutput(&logOut)
	serveLogged(t)
	if n := bytes.Count(logOut.Bytes(), []byte("\n")); n != 2 {
		t.Fatalf("wrote %d lines to the log package's own output:\n%s", n, logOut.String())
	}
}
