package modules_test

import (
	"os/exec"
	"strings"
	"testing"
)

// The split this module exists to make, measured in both directions.
//
// It is measured rather than intended because the application this code came
// from had exactly this coupling and nobody saw it: one 1.1 KB file declared
// the plugin interface, imported api/app for it, and thereby dragged the
// whole framework into the registry — and into the two packages that
// imported the registry, neither of which had any business linking a web
// server. An import added in the wrong file is invisible until somebody
// profiles a binary.
func TestTheRootPackageIsStandardLibraryOnly(t *testing.T) {
	for _, pkg := range deps(t, "github.com/lemmego/modules") {
		// A standard-library import path has no dot in its first segment.
		// Everything else is somebody's domain name.
		first, _, _ := strings.Cut(pkg, "/")
		if strings.Contains(first, ".") {
			t.Errorf("the root package reaches %s; it must stay standard library only, "+
				"so that a command-line tool, a migration or a worker can ask what "+
				"modules exist without linking a framework", pkg)
		}
	}
}

// The store reaches the ORM and nothing above it. A migration that pulled in
// api/app would pull in a web server.
func TestTheStoreReachesTheORMAndNotTheFramework(t *testing.T) {
	var reachesORM bool
	for _, pkg := range deps(t, "github.com/lemmego/modules/store") {
		switch {
		case pkg == "github.com/lemmego/orm":
			reachesORM = true
		case strings.HasPrefix(pkg, "github.com/lemmego/api"),
			strings.HasPrefix(pkg, "github.com/lemmego/inertia"):
			t.Errorf("the store reaches %s; it must stay framework-free", pkg)
		}
	}
	if !reachesORM {
		t.Error("the store does not reach orm, so this test is not measuring what it claims")
	}
}

// And the host seam is the opposite half: it DOES reach the framework,
// because carrying the framework is the whole reason it is a separate
// package — and it must not reach the ORM, because a plugin's routes have no
// business knowing how enablement is stored.
func TestTheHostSeamReachesTheFrameworkAndNotTheORM(t *testing.T) {
	var reachesApp bool
	for _, pkg := range deps(t, "github.com/lemmego/modules/host") {
		switch {
		case pkg == "github.com/lemmego/api/app":
			reachesApp = true
		case pkg == "github.com/lemmego/orm":
			t.Errorf("the host seam reaches %s; the store is where persistence lives, "+
				"and a build that wires routes without a database should not link it", pkg)
		}
	}
	if !reachesApp {
		t.Error("the host seam does not reach api/app, so this test is not measuring " +
			"what it claims")
	}
}

func deps(t *testing.T, pkg string) []string {
	t.Helper()
	out, err := exec.Command("go", "list", "-deps", pkg).Output()
	if err != nil {
		t.Fatalf("go list -deps %s: %v", pkg, err)
	}
	var packages []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		// go list -deps includes the package itself, which is not a
		// dependency of anything.
		if line == "" || line == pkg {
			continue
		}
		packages = append(packages, line)
	}
	return packages
}
