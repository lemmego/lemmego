package mcp

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/logger"
)

func logToolServer(t *testing.T, dir string) *Server {
	t.Helper()
	// The configure phase alone: the logger provider resolves its
	// *logger.Config, LOG_FILE in dir, and opens nothing.
	a := app.Configure(app.WithEnv(map[string]string{"LOG_FILE": filepath.Join(dir, "app.log")}))
	a.WithProviders([]app.Provider{&logger.Provider{}})
	app.Configs(a)
	return New(a)
}

// The directory comes from the *logger.Config the logger provider resolved:
// wherever LOG_FILE puts the log is where the tools read it.
func TestTheLogDirectoryIsLogFilesDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	if err := os.WriteFile(path, []byte("ERROR from LOG_FILE's directory\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	a := app.Configure(app.WithEnv(map[string]string{"LOG_FILE": filepath.Join(dir, "other.log")}))
	a.WithProviders([]app.Provider{&logger.Provider{}})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}

	got, err := New(a).resolveLogFile("")
	if err != nil || got != path {
		t.Fatalf("resolveLogFile() = %q, %v; want %q", got, err, path)
	}
}

func TestTailLinesKeepsNewestMatchingLinesAndBoundsTheRing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte("skip\nmatch one\nmatch two\nmatch three\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, scanned, err := tailLines(path, 2, "match")
	if err != nil {
		t.Fatal(err)
	}
	if scanned != 3 || strings.Join(got, "|") != "match two|match three" {
		t.Fatalf("tailLines = %#v, scanned %d", got, scanned)
	}
}

func TestTailLinesReadsLargeLogEntriesAndReportsMissingFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.log")
	line := strings.Repeat("x", 70*1024)
	if err := os.WriteFile(path, []byte(line+"\nlast\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, scanned, err := tailLines(path, maxLogScan+1, "")
	if err != nil {
		t.Fatal(err)
	}
	if scanned != 2 || len(got) != 2 || got[0] != line || got[1] != "last" {
		t.Fatalf("large tail returned %d lines after scanning %d", len(got), scanned)
	}
	if _, _, err := tailLines(filepath.Join(t.TempDir(), "missing.log"), 1, ""); err == nil {
		t.Fatal("missing file returned no error")
	}
}

func TestResolveLogFilePicksLatestAndKeepsRequestedPathInsideLogDir(t *testing.T) {
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "old.log")
	newPath := filepath.Join(dir, "new.log")
	for _, path := range []string{oldPath, newPath} {
		if err := os.WriteFile(path, []byte("entry\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(oldPath, old, old); err != nil {
		t.Fatal(err)
	}
	server := logToolServer(t, dir)

	latest, err := server.resolveLogFile("")
	if err != nil || latest != newPath {
		t.Fatalf("latest file = %q, err = %v", latest, err)
	}
	requested, err := server.resolveLogFile("../new.log")
	if err != nil || requested != newPath {
		t.Fatalf("requested file = %q, err = %v", requested, err)
	}
	if _, err := server.resolveLogFile("missing.log"); err == nil {
		t.Fatal("missing requested file returned no error")
	}
}

func TestReadLogEntriesAndLastErrorReturnUsefulRecentRecords(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "current.log")
	if err := os.WriteFile(path, []byte("INFO started\nERROR first\nINFO recovered\nPanic latest\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := logToolServer(t, dir)

	result, entries, err := server.readLogEntries(context.Background(), nil, readLogInput{Lines: 2})
	if err != nil {
		t.Fatal(err)
	}
	if entries.Scanned != 4 || strings.Join(entries.Entries, "|") != "INFO recovered|Panic latest" || !strings.Contains(toolText(result), "2 of the last 4 lines") {
		t.Fatalf("log entries = %#v; text = %q", entries, toolText(result))
	}

	_, last, err := server.lastError(context.Background(), nil, emptyInput{})
	if err != nil {
		t.Fatal(err)
	}
	if !last.Found || last.Entry != "Panic latest" {
		t.Fatalf("last error = %#v", last)
	}
}

func TestLastErrorReportsWhenNoErrorWasLogged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "current.log")
	if err := os.WriteFile(path, []byte("INFO started\nDEBUG ready\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, out, err := logToolServer(t, dir).lastError(context.Background(), nil, emptyInput{})
	if err != nil || out.Found || out.File != path {
		t.Fatalf("last error = %#v, err = %v", out, err)
	}
}
