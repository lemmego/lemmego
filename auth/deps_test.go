package auth_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"testing"
)

// auth must not require apptest, not even for tests.
//
// apptest requires auth — it boots a real application and signs requests in —
// so a test dependency the other way makes a module require cycle. Go
// permits one, and this repository already carries one between gpa and its
// drivers and has written it down as debt; adding a second to the module
// almost everything else depends on is the wrong trade.
//
// This guard exists because the obvious way to test the loader bridge
// reintroduces it: asserting that an unresolvable credential is a 401 rather
// than a 503 reads most naturally as an HTTP test, and apptest is what makes
// those pleasant. Check plus SetSubject exercises the same path with no
// cycle, which is how the rest of this package is tested — so the guard
// names the alternative rather than only forbidding the import.
func TestAuthDoesNotRequireApptest(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("reading auth package directory: %v", err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".go" {
			continue
		}
		file, err := parser.ParseFile(fset, entry.Name(), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parsing imports in %s: %v", entry.Name(), err)
		}
		for _, imported := range file.Imports {
			if imported.Path.Value == `"lemmego.org/apptest"` || imported.Path.Value == `"github.com/lemmego/apptest"` {
				t.Errorf("%s imports apptest, which depends on auth and creates a package cycle. Use Auth.Check with SetSubject and newCheckContext (a real app.NewContext) to exercise the same classification without an HTTP test dependency.", entry.Name())
			}
		}
	}
}
