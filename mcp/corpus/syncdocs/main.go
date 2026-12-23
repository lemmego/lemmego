// Command syncdocs refreshes the vendored documentation snapshot from a
// checkout of the documentation site.
//
// The snapshot exists because the site is a separate repository, so the server
// cannot embed it directly — and without a snapshot `search-docs` answered
// nothing at all for anybody whose project did not happen to sit beside a
// checkout, which was every real user.
//
//	go run ./corpus/syncdocs ../lemmego.github.io
//
// With no argument it syncs from the checkout LEMMEGO_DOCS_SITE names, the
// variable the drift test reads, so one setting serves both.
//
// Run it after changing the documentation. TestCorpusMatchesTheSite fails in a
// tree that holds both repositories when it has not been run, because a
// snapshot nobody is forced to refresh is a snapshot that silently goes stale.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"lemmego.org/mcp/corpus/internal/docsync"
)

func main() {
	var site string
	switch {
	case len(os.Args) == 2:
		site = os.Args[1]
	case len(os.Args) == 1 && os.Getenv(docsync.SiteEnv) != "":
		site = os.Getenv(docsync.SiteEnv)
	default:
		fmt.Fprintf(os.Stderr, "usage: syncdocs [path to lemmego.github.io checkout]\n"+
			"with no path, %s names the checkout, and it is unset\n", docsync.SiteEnv)
		os.Exit(2)
	}
	src, err := docsync.ResolveDocsDir(site)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	dst := filepath.Join("corpus", "docs")
	n, err := docsync.Sync(src, dst)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := docsync.WriteProvenance(filepath.Join("corpus", "snapshot.txt"), src, n); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("synced %d pages from %s into %s\n", n, src, dst)
}
