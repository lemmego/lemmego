package emailcheck_test

import (
	"os/exec"
	"strings"
	"testing"
)

// TestTheRootReachesNoFramework pins this package's dependency set: the
// standard library, golang.org/x/net/idna (with the golang.org/x/text tables
// it reads) and lemmego.org/ctxkey, the leaf package that declares the
// context key. A command-line tool or a worker can check an address without
// linking a web server, and the provider in emailcheck/provider is where the
// framework is allowed.
func TestTheRootReachesNoFramework(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatalf("listing dependencies: %v", err)
	}
	for _, dep := range strings.Fields(string(out)) {
		switch {
		case dep == "lemmego.org/emailcheck",
			dep == "lemmego.org/ctxkey",
			strings.HasPrefix(dep, "golang.org/x/net/idna"),
			strings.HasPrefix(dep, "golang.org/x/text/"):
			continue
		}
		// A standard-library path has no dot in its first segment.
		first, _, _ := strings.Cut(dep, "/")
		if strings.Contains(first, ".") {
			t.Errorf("the root package depends on %s; only the standard library, "+
				"golang.org/x/net/idna and lemmego.org/ctxkey belong here. If it is "+
				"app, it belongs in emailcheck/provider.", dep)
		}
	}
}

// And the provider is where the framework dependency lives, so the split is
// measured rather than intended.
func TestTheProviderReachesTheFramework(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "./provider").Output()
	if err != nil {
		t.Fatalf("listing the provider's dependencies: %v", err)
	}
	if !strings.Contains(string(out), "lemmego.org/app\n") {
		t.Error("the provider does not reach lemmego.org/app, so this test is not measuring what it claims")
	}
}
