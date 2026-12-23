package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// zoneFreeNowMethods read nothing of the zone time.Now() carries, so calling
// one of them straight on it is safe whatever the machine's zone.
var zoneFreeNowMethods = map[string]bool{
	"UTC": true, "Unix": true, "UnixNano": true, "UnixMilli": true, "UnixMicro": true,
}

// Generated code reads the clock in UTC. The users table's created_at is a
// DATETIME — TIMESTAMP on Postgres — which keeps no offset, and the scaffolded
// models set it to time.Now().Format(time.RFC3339): a local time, stored as
// its wall clock and read back as UTC. A project on a machine six hours east
// of Greenwich answered a registration with 19:54:17+06:00 and the login after
// it with 19:54:17Z, and kept every account six hours younger than it was.
//
// So every time.Now() in a generated Go file is followed by .UTC(), or by a
// method that reads no zone (Unix, UnixNano, ...). And the user model's
// timestamps are time.Time, which the lemmego ORM stamps in UTC itself, and
// which the generated route tests check under a zone that is not UTC.
func TestScaffoldedCodeReadsTheClockInUTC(t *testing.T) {
	for _, cfg := range authCombinations() {
		t.Run(cfg.Name, func(t *testing.T) {
			root := scaffoldContractProject(t, cfg)
			assertClockReadInUTC(t, root)

			if !cfg.EnableAuth || cfg.SQLDriver == SQLNone {
				return
			}
			user := readGenerated(t, root, "internal/models/user.go")
			for _, field := range []string{"CreatedAt", "UpdatedAt"} {
				if got := structFieldType(t, user, "User", field); got != "time.Time" {
					t.Errorf("models.User.%s is %s, want time.Time", field, got)
				}
			}
			routesTest := readGenerated(t, root, "internal/routes/routes_test.go")
			if !strings.Contains(routesTest, "func TestARegistrationIsStampedInUTC(") {
				t.Error("the generated route tests do not check that a registration is stamped in UTC")
			}
			if !strings.Contains(routesTest, "func TestARegistrationAnswersTheStoredID(") {
				t.Error("the generated route tests do not check the id a registration answers")
			}
			// Bun reads a generated key back only for a field it knows is one.
			if cfg.ORM == OrmBun && !strings.Contains(user, `bun:"id,pk,autoincrement"`) {
				t.Error("models.User.ID is not tagged as Bun's autoincrement key, so a registration answers id 0")
			}
		})
	}
}

// assertClockReadInUTC reports every time.Now() in a generated Go file that is
// not immediately read in UTC or through a zone-free method.
func assertClockReadInUTC(t *testing.T, root string) {
	t.Helper()
	fset := token.NewFileSet()
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || filepath.Ext(path) != ".go" {
			return err
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		safe := map[*ast.CallExpr]bool{}
		var calls []*ast.CallExpr
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.SelectorExpr:
				if call, ok := node.X.(*ast.CallExpr); ok && isTimeNow(call) && zoneFreeNowMethods[node.Sel.Name] {
					safe[call] = true
				}
			case *ast.CallExpr:
				if isTimeNow(node) {
					calls = append(calls, node)
				}
			}
			return true
		})
		for _, call := range calls {
			if !safe[call] {
				rel, _ := filepath.Rel(root, path)
				t.Errorf("%s:%d reads time.Now() in the machine's zone; use time.Now().UTC()",
					rel, fset.Position(call.Pos()).Line)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func isTimeNow(call *ast.CallExpr) bool {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "Now" {
		return false
	}
	pkg, ok := selector.X.(*ast.Ident)
	return ok && pkg.Name == "time" && pkg.Obj == nil
}

// structFieldType is the type of a struct field as it is written in source.
func structFieldType(t *testing.T, source, typeName, fieldName string) string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := ""
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.TypeSpec)
		if !ok || spec.Name.Name != typeName {
			return true
		}
		if st, ok := spec.Type.(*ast.StructType); ok {
			for _, field := range st.Fields.List {
				for _, name := range field.Names {
					if name.Name == fieldName {
						found = exprString(field.Type)
					}
				}
			}
		}
		return false
	})
	if found == "" {
		t.Fatalf("%s has no field %s", typeName, fieldName)
	}
	return found
}
