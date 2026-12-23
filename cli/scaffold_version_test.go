package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// scaffoldVersionFile and scaffoldPinsFile are relative to this package's
// directory, which is where `go test` runs. A git object name takes them as
// "origin/main:./_scaffold/VERSION": without the "./", git reads the path
// from the repository's root, where there is no _scaffold.
const (
	scaffoldVersionFile = "_scaffold/VERSION"
	scaffoldPinsFile    = "_scaffold/stubs/versions.json"
)

// TestTheScaffoldVersionMovesWithARelease holds _scaffold/VERSION to the
// release process: it changes when, and only when, the lemmego.org version
// new projects pin does — in the `chore: release vX.Y.Z` commit, which bumps
// both (patch for a patch release, minor for a minor one).
//
// A scaffold change between releases needs no bump. `lemmego new` generates
// from the copy embedded in its own binary (embeddedScaffoldOnly), so an edit
// reaches users with the next tagged CLI, VERSION or not; the disk cache whose
// refresh VERSION once decided is no longer read. What this catches is a
// release that moves the pin and forgets VERSION, or a VERSION bumped outside
// one.
//
// It compares against origin/main and skips, saying so, where there is none:
// a pull request's shallow checkout in CI fetches only the merge commit.
func TestTheScaffoldVersionMovesWithARelease(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	if exec.Command(git, "rev-parse", "--verify", "--quiet", "origin/main").Run() != nil {
		t.Skip("no origin/main to compare against (a shallow or detached checkout); nothing checked")
	}

	baseVersion := gitShowFile(t, git, "origin/main", scaffoldVersionFile)
	basePins := gitShowFile(t, git, "origin/main", scaffoldPinsFile)
	current, err := os.ReadFile(scaffoldVersionFile)
	if err != nil {
		t.Fatal(err)
	}
	pins, err := os.ReadFile(scaffoldPinsFile)
	if err != nil {
		t.Fatal(err)
	}

	before, after := strings.TrimSpace(baseVersion), strings.TrimSpace(string(current))
	basePin, pin := lemmegoPin(t, basePins), lemmegoPin(t, string(pins))
	switch {
	case pin != basePin && after == before:
		t.Errorf("%s pins lemmego.org at %s, against %s on origin/main, but %s is still %q.\n"+
			"A release moves both in its `chore: release` commit: bump %s, patch for a "+
			"patch release and minor for a minor one.",
			scaffoldPinsFile, pin, basePin, scaffoldVersionFile, before, scaffoldVersionFile)
	case pin == basePin && after != before:
		t.Errorf("%s is %q, against %q on origin/main, but the lemmego.org pin is still %s.\n"+
			"The scaffold's version moves with a release, in the `chore: release` commit "+
			"that moves the pin; a scaffold change between releases ships in the next "+
			"CLI without one.",
			scaffoldVersionFile, after, before, pin)
	}
}

// gitShowFile reads path, relative to this package, as it is at rev. The file
// is on main, so failing to read it is the test's own fault — the path spec
// once named the repository's root, and the test skipped on every run without
// checking anything — and fails rather than skips.
func gitShowFile(t *testing.T, git, rev, path string) string {
	t.Helper()
	out, err := exec.Command(git, "show", rev+":./"+path).Output()
	if err != nil {
		t.Fatalf("git show %s:./%s: %v", rev, path, err)
	}
	return string(out)
}

func lemmegoPin(t *testing.T, versions string) string {
	t.Helper()
	var pins map[string]string
	if err := json.Unmarshal([]byte(versions), &pins); err != nil {
		t.Fatalf("%s: %v", scaffoldPinsFile, err)
	}
	pin := pins["lemmego.org"]
	if pin == "" {
		t.Fatalf("%s pins no lemmego.org", scaffoldPinsFile)
	}
	return pin
}
