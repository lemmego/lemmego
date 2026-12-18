package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A generated project's configuration is a set of functions composed by
// configs.All, handed to the application in main and to apptest in a test.
// There is no package-level configuration to fill from init any more, so a
// file that still did would not compile — and a function All forgot to call
// would compile and configure nothing, which is the failure worth catching
// here, offline, for every combination that writes a different set of files.
func TestGeneratedConfigsAreFunctionsComposedByAll(t *testing.T) {
	for _, tt := range []struct {
		name string
		cfg  ProjectConfig
	}{
		{name: "defaults", cfg: ProjectConfig{ModuleName: "example.com/cfgdefaults"}},
		{name: "everything off", cfg: ProjectConfig{
			ModuleName: "example.com/cfgminimal", Preset: PresetRESTAPI,
			SQLDriver: SQLNone, CacheDriver: CacheNone, QueueDriver: QueueNone,
			SessionDriver: SessionMemory,
		}},
		{name: "all redis", cfg: ProjectConfig{
			ModuleName: "example.com/cfgredis", Preset: PresetRESTAPI,
			SQLDriver: SQLPostgres, ORM: OrmGORM, CacheDriver: CacheRedis,
			QueueDriver: QueueRedis, SessionDriver: SessionRedis, FilesystemDisk: DiskS3,
		}},
		{name: "postgres with search and a sql queue", cfg: ProjectConfig{
			ModuleName: "example.com/cfgsearch", Preset: PresetRESTAPI,
			SQLDriver: SQLPostgres, ORM: OrmLemmego, QueueDriver: QueueSQL,
			CacheDriver: CacheFile, Modules: []Module{ModuleSearch},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := scaffoldContractProject(t, tt.cfg)
			dir := filepath.Join(root, "internal", "configs")

			defined, composed := map[string]bool{}, map[string]bool{}
			fset := token.NewFileSet()
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if !strings.HasSuffix(entry.Name(), ".go") {
					continue
				}
				path := filepath.Join(dir, entry.Name())
				file, err := parser.ParseFile(fset, path, nil, 0)
				if err != nil {
					t.Fatal(err)
				}
				for _, decl := range file.Decls {
					fn, ok := decl.(*ast.FuncDecl)
					if !ok || fn.Recv != nil {
						continue
					}
					if fn.Name.Name == "init" {
						t.Errorf("%s has an init function; configuration is a function All calls", entry.Name())
					}
					if fn.Name.Name == "All" {
						ast.Inspect(fn.Body, func(n ast.Node) bool {
							if call, ok := n.(*ast.CallExpr); ok {
								if ident, ok := call.Fun.(*ast.Ident); ok {
									composed[ident.Name] = true
								}
							}
							return true
						})
						continue
					}
					if fn.Name.IsExported() && returnsConfigM(fn) {
						defined[fn.Name.Name] = true
					}
				}
			}

			if len(composed) == 0 {
				t.Fatal("internal/configs has no All, or All calls nothing")
			}
			if got, want := sortedKeys(composed), sortedKeys(defined); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("All calls %v, but internal/configs defines %v", got, want)
			}

			test := readGenerated(t, root, "internal/routes/routes_test.go")
			if !strings.Contains(test, "apptest.WithConfig(configs.All())") {
				t.Error("the example test does not build its configuration with configs.All()")
			}
		})
	}
}

func returnsConfigM(fn *ast.FuncDecl) bool {
	if fn.Type.Params.NumFields() != 0 || fn.Type.Results.NumFields() != 1 {
		return false
	}
	sel, ok := fn.Type.Results.List[0].Type.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "config" && sel.Sel.Name == "M"
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
