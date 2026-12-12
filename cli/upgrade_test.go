package cli

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// stampedTag is what the binary under test pretends it was built as.
const stampedTag = "v9.9.9"

// fakeRelease is GitHub's release host for one published version: the
// /releases/latest redirect, the platform binary and its .md5.
type fakeRelease struct {
	latest   string // tag /releases/latest redirects to; empty answers 200, as with no release
	tag      string // the release whose assets exist
	binary   []byte
	checksum string // the .md5 body; defaults to the binary's real sum
	noMD5    bool   // publish no .md5 at all

	mu       sync.Mutex
	requests []string
}

func (f *fakeRelease) requested() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

func serveRelease(t *testing.T, f *fakeRelease) {
	t.Helper()
	if f.checksum == "" {
		sum := md5.Sum(f.binary)
		f.checksum = hex.EncodeToString(sum[:]) + "\n"
	}
	asset := "/releases/download/" + f.tag + "/" + releaseAssetName(f.tag, runtime.GOOS, runtime.GOARCH)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		switch r.URL.Path {
		case "/releases/latest":
			if f.latest == "" {
				w.WriteHeader(http.StatusOK)
				return
			}
			http.Redirect(w, r, "/releases/tag/"+f.latest, http.StatusFound)
		case asset:
			_, _ = w.Write(f.binary)
		case asset + ".md5":
			if f.noMD5 {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(f.checksum))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	oldURL, oldClient := upgradeReleasesURL, upgradeHTTPClient
	upgradeReleasesURL, upgradeHTTPClient = server.URL+"/releases", server.Client()
	t.Cleanup(func() { upgradeReleasesURL, upgradeHTTPClient = oldURL, oldClient })
}

// fakeBinary is a "lemmego" that answers --version the way the real one does.
func fakeBinary(version string) []byte {
	return []byte("#!/bin/sh\necho \"lemmego version " + version + "\"\n")
}

func requireShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in binary is a shell script")
	}
}

// installed is a binary at a temporary path, standing in for this one.
func installed(t *testing.T, contents string) string {
	t.Helper()
	target := filepath.Join(t.TempDir(), "lemmego")
	if err := os.WriteFile(target, []byte(contents), 0o755); err != nil {
		t.Fatal(err)
	}
	return target
}

func TestUpgradeInstallsTheLatestRelease(t *testing.T) {
	requireShell(t)
	release := &fakeRelease{latest: "v9.9.9", tag: "v9.9.9", binary: fakeBinary("v9.9.9")}
	serveRelease(t, release)
	target := installed(t, "old binary")

	var out bytes.Buffer
	if err := runUpgrade(context.Background(), &out, target, "", false); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	got, _ := os.ReadFile(target)
	if !bytes.Equal(got, release.binary) {
		t.Fatalf("target holds %q, want the release binary", got)
	}
	if info, _ := os.Stat(target); info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("installed binary is not executable: %v", info.Mode())
	}
	if !strings.Contains(out.String(), "to v9.9.9") {
		t.Fatalf("output = %q", out.String())
	}
	assertNoStagedFiles(t, filepath.Dir(target))
}

// --version installs that release, older ones included, and does not ask
// which is the latest.
func TestUpgradeInstallsTheRequestedVersion(t *testing.T) {
	requireShell(t)
	release := &fakeRelease{latest: "v9.9.9", tag: "v0.3.7", binary: fakeBinary("v0.3.7")}
	serveRelease(t, release)
	target := installed(t, "old binary")

	if err := runUpgrade(context.Background(), &bytes.Buffer{}, target, "0.3.7", false); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if got, _ := os.ReadFile(target); !bytes.Equal(got, release.binary) {
		t.Fatalf("target holds %q, want v0.3.7", got)
	}
	for _, request := range release.requested() {
		if strings.HasSuffix(request, "/releases/latest") {
			t.Fatalf("asked for the latest release although a version was given: %v", release.requested())
		}
	}
}

func TestUpgradeDoesNothingWhenAlreadyAtThatVersion(t *testing.T) {
	release := &fakeRelease{latest: "v9.9.9", tag: "v9.9.9", binary: fakeBinary("v9.9.9")}
	serveRelease(t, release)
	oldVersion := version
	version = stampedTag
	t.Cleanup(func() { version = oldVersion })
	target := installed(t, "current binary")

	var out bytes.Buffer
	if err := runUpgrade(context.Background(), &out, target, "", false); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "current binary" {
		t.Fatalf("target was replaced: %q", got)
	}
	if requests := release.requested(); len(requests) != 1 {
		t.Fatalf("requests = %v, want only the latest-release lookup", requests)
	}
	if !strings.Contains(out.String(), "already installed") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestUpgradeForceReinstallsTheSameVersion(t *testing.T) {
	requireShell(t)
	release := &fakeRelease{latest: "v9.9.9", tag: "v9.9.9", binary: fakeBinary("v9.9.9")}
	serveRelease(t, release)
	oldVersion := version
	version = stampedTag
	t.Cleanup(func() { version = oldVersion })
	target := installed(t, "damaged binary")

	if err := runUpgrade(context.Background(), &bytes.Buffer{}, target, "", true); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if got, _ := os.ReadFile(target); !bytes.Equal(got, release.binary) {
		t.Fatalf("--force left %q in place", got)
	}
}

// A download that does not match its published checksum never replaces the
// binary, and leaves nothing behind.
func TestUpgradeRefusesABinaryThatFailsItsChecksum(t *testing.T) {
	release := &fakeRelease{latest: "v9.9.9", tag: "v9.9.9", binary: fakeBinary("v9.9.9"),
		checksum: strings.Repeat("0", 32)}
	serveRelease(t, release)
	target := installed(t, "old binary")

	err := runUpgrade(context.Background(), &bytes.Buffer{}, target, "", false)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("err = %v, want a checksum failure", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "old binary" {
		t.Fatalf("target was replaced: %q", got)
	}
	assertNoStagedFiles(t, filepath.Dir(target))
}

// Without a published checksum nothing is installed: the checksum is what
// tells a complete download from a truncated one. The shell installer skips
// the check when the .md5 is missing; this does not.
func TestUpgradeRequiresThePublishedChecksum(t *testing.T) {
	release := &fakeRelease{latest: "v9.9.9", tag: "v9.9.9", binary: fakeBinary("v9.9.9"), noMD5: true}
	serveRelease(t, release)
	target := installed(t, "old binary")

	err := runUpgrade(context.Background(), &bytes.Buffer{}, target, "", false)
	if err == nil || !strings.Contains(err.Error(), ".md5") {
		t.Fatalf("err = %v, want one naming the missing .md5", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "old binary" {
		t.Fatalf("target was replaced: %q", got)
	}
	assertNoStagedFiles(t, filepath.Dir(target))
}

func TestUpgradeNamesAnUnreadableChecksum(t *testing.T) {
	serveRelease(t, &fakeRelease{latest: "v9.9.9", tag: "v9.9.9", binary: fakeBinary("v9.9.9"), checksum: "not a checksum"})
	err := runUpgrade(context.Background(), &bytes.Buffer{}, installed(t, "old binary"), "", false)
	if err == nil || !strings.Contains(err.Error(), "holds no checksum") {
		t.Fatalf("err = %v, want one saying the .md5 holds no checksum", err)
	}
}

// A binary that downloads intact but does not report the version asked for —
// or does not run here at all — fails before it replaces this one.
func TestUpgradeRefusesABinaryThatDoesNotRunAsThatVersion(t *testing.T) {
	requireShell(t)
	release := &fakeRelease{latest: "v9.9.9", tag: "v9.9.9", binary: fakeBinary("v1.0.0")}
	serveRelease(t, release)
	target := installed(t, "old binary")

	if err := runUpgrade(context.Background(), &bytes.Buffer{}, target, "", false); err == nil {
		t.Fatal("installed a binary reporting the wrong version")
	}
	if got, _ := os.ReadFile(target); string(got) != "old binary" {
		t.Fatalf("target was replaced: %q", got)
	}
	assertNoStagedFiles(t, filepath.Dir(target))
}

func TestUpgradeReportsAVersionThatWasNeverReleased(t *testing.T) {
	serveRelease(t, &fakeRelease{latest: "v9.9.9", tag: "v9.9.9", binary: fakeBinary("v9.9.9")})
	target := installed(t, "old binary")

	err := runUpgrade(context.Background(), &bytes.Buffer{}, target, "v0.0.1", false)
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("err = %v, want one saying the release does not exist", err)
	}
}

func TestUpgradeWithoutALatestReleaseAsksForAVersion(t *testing.T) {
	serveRelease(t, &fakeRelease{tag: "v9.9.9", binary: fakeBinary("v9.9.9")})
	err := runUpgrade(context.Background(), &bytes.Buffer{}, installed(t, "old"), "", false)
	if err == nil || !strings.Contains(err.Error(), "--version") {
		t.Fatalf("err = %v, want one suggesting --version", err)
	}
}

// The version goes into a URL and a file name, so only a release tag is
// accepted.
func TestNormaliseReleaseTag(t *testing.T) {
	for in, want := range map[string]string{"v0.3.7": "v0.3.7", "0.3.7": "v0.3.7", " v1.2.3-rc.1 ": "v1.2.3-rc.1"} {
		if got, err := normaliseReleaseTag(in); err != nil || got != want {
			t.Errorf("normaliseReleaseTag(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "latest", "v1.2", "v1.2.3/../../x", "v1.2.3?x=1"} {
		if got, err := normaliseReleaseTag(in); err == nil {
			t.Errorf("normaliseReleaseTag(%q) = %q, want an error", in, got)
		}
	}
}

func TestReleaseAssetNameMatchesTheReleaseWorkflow(t *testing.T) {
	if got := releaseAssetName("v0.3.7", "darwin", "arm64"); got != "lemmego-v0.3.7-darwin-arm64" {
		t.Errorf("darwin asset = %q", got)
	}
	if got := releaseAssetName("v0.3.7", "windows", "amd64"); got != "lemmego-v0.3.7-windows-amd64.exe" {
		t.Errorf("windows asset = %q", got)
	}
}

// The command is registered, with --version and --force, and reachable as
// update too.
func TestUpgradeIsRegistered(t *testing.T) {
	registerOnce.Do(registerCommands)
	cmd, _, err := rootCmd.Find([]string{"update"})
	if err != nil || cmd != upgradeCmd {
		t.Fatalf("update resolves to %v, %v; want the upgrade command", cmd, err)
	}
	for _, flag := range []string{"version", "force"} {
		if upgradeCmd.Flags().Lookup(flag) == nil {
			t.Errorf("upgrade has no --%s flag", flag)
		}
	}
}

func assertNoStagedFiles(t *testing.T, dir string) {
	t.Helper()
	if leftovers, _ := filepath.Glob(filepath.Join(dir, ".lemmego-upgrade-*")); len(leftovers) != 0 {
		t.Fatalf("staged files left behind: %v", leftovers)
	}
}
