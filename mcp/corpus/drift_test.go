package corpus

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"lemmego.org/mcp/corpus/internal/docsync"
)

// siteCheckouts are where the documentation repository can sit relative to
// this package. The first is the monorepo's layout — lemmego/ and
// lemmego.github.io/ side by side, this package at lemmego/mcp/corpus — and
// the second the standalone mcp repository it replaced. The test looked only
// at the second, so after the modules were unified it skipped everywhere.
var siteCheckouts = []string{"../../../lemmego.github.io", "../../lemmego.github.io"}

// syncdocsArgument is the site's path as syncdocs takes it, run from mcp/.
const syncdocsArgument = "../../lemmego.github.io"

// findSite returns the documentation directory of the first checkout that
// has one.
func findSite() (string, bool) {
	for _, checkout := range siteCheckouts {
		if dir, err := docsync.ResolveDocsDir(checkout); err == nil {
			return dir, true
		}
	}
	return "", false
}

// TestCorpusMatchesTheSite fails when the snapshot and the documentation
// checkout disagree.
//
// This is the gate, and where it runs is the point. CI checks out this
// repository alone, so it has no documentation and this test skips there,
// saying so — correctly, because nothing in this repository can change the
// documentation. The drift is created in the working tree that has both,
// where somebody edits a page; that is where this fires.
//
// Without it the snapshot is exactly the trap the scaffold's VERSION file
// was: a copy that silently stops matching, where the fix is already written
// and simply reaches nobody.
func TestCorpusMatchesTheSite(t *testing.T) {
	src, ok := findSite()
	if !ok {
		t.Skipf("no documentation checkout at %s: nothing to compare", strings.Join(siteCheckouts, " or "))
	}

	live, err := docsync.Pages(src)
	if err != nil {
		t.Fatalf("reading the checkout: %v", err)
	}
	snapshot, err := docsync.Pages(filepath.Join("docs"))
	if err != nil {
		t.Fatalf("reading the snapshot: %v", err)
	}

	var added, removed, changed []string
	for page, body := range live {
		have, ok := snapshot[page]
		switch {
		case !ok:
			added = append(added, page)
		case string(have) != string(body):
			changed = append(changed, page)
		}
	}
	for page := range snapshot {
		if _, ok := live[page]; !ok {
			removed = append(removed, page)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	sort.Strings(changed)

	if len(added)+len(removed)+len(changed) == 0 {
		return
	}

	var b strings.Builder
	b.WriteString("the embedded documentation snapshot no longer matches the site.\n")
	for label, pages := range map[string][]string{
		"only on the site":     added,
		"only in the snapshot": removed,
		"different in each":    changed,
	} {
		if len(pages) == 0 {
			continue
		}
		b.WriteString("\n  " + label + ":\n")
		for _, page := range pages {
			b.WriteString("    " + page + "\n")
		}
	}
	b.WriteString("\nrefresh it with, from mcp/:\n    go run ./corpus/syncdocs " + syncdocsArgument + "\n")
	t.Fatal(b.String())
}

// TestProvenanceIsReadable keeps the generated note parseable, since a tool
// reports it to the agent.
func TestProvenanceIsReadable(t *testing.T) {
	if _, err := os.Stat("snapshot.txt"); err != nil {
		t.Fatalf("no snapshot.txt: run go run ./corpus/syncdocs %s from mcp/", syncdocsArgument)
	}
	got := Provenance()
	for _, want := range []string{"pages", "docs@", "taken"} {
		if !strings.Contains(got, want) {
			t.Errorf("provenance %q is missing %q", got, want)
		}
	}
}
