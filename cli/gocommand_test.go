package cli

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestGoCommandShowsGoDownloadingAndKeepsItOutOfTheData: go list prints
// "go: downloading …" on standard error while it fetches modules, which can
// take over a minute after the module cache is cleared. The user sees it as
// it happens, and the JSON on standard output comes back without it — mixed
// in, as it was, the JSON did not decode.
func TestGoCommandShowsGoDownloadingAndKeepsItOutOfTheData(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	progress := &syncBuffer{}
	script := `echo "go: downloading example.test/module v1.2.3" >&2; sleep 0.4; echo '{"ImportPath":"example.test/module"}'`
	started := time.Now()
	output, err := runStreamingStderr(t.TempDir(), progress, 100*time.Millisecond, "sh", "-c", script)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(output)); got != `{"ImportPath":"example.test/module"}` {
		t.Fatalf("output = %q; want the JSON alone", got)
	}
	if _, err := decodeFrontendPackages(output); err != nil {
		t.Fatalf("decoding the output: %v", err)
	}
	shown := progress.String()
	if !strings.Contains(shown, "  go: downloading example.test/module v1.2.3\n") {
		t.Fatalf("progress = %q; want Go's downloading line, indented", shown)
	}
	if !strings.Contains(shown, "Still resolving Go packages") {
		t.Fatalf("progress = %q; want the note a slow command prints", shown)
	}
	if time.Since(started) < 400*time.Millisecond {
		t.Fatal("returned before the command finished")
	}
}

// TestGoCommandFailureCarriesStderr: a failed go list says why.
func TestGoCommandFailureCarriesStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	progress := &syncBuffer{}
	_, err := runStreamingStderr(t.TempDir(), progress, time.Minute, "sh", "-c", `echo "go: cannot find main module" >&2; exit 1`)
	if err == nil || !strings.Contains(err.Error(), "go: cannot find main module") {
		t.Fatalf("err = %v; want Go's message", err)
	}
	if strings.Contains(progress.String(), "Still resolving") {
		t.Fatalf("a quick failure printed the slow note: %q", progress.String())
	}
}
