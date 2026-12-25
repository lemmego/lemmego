package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// configCombinations are the projects whose configuration differs: what each
// writes into internal/configs and .env.example depends on the database, the
// drivers, the disk, authentication and the modules.
func configCombinations() []ProjectConfig {
	configs := []ProjectConfig{
		{Name: "cfgdefaults", ModuleName: "example.com/cfgdefaults"},
		{Name: "cfgminimal", ModuleName: "example.com/cfgminimal", Preset: PresetRESTAPI,
			SQLDriver: SQLNone, CacheDriver: CacheNone, QueueDriver: QueueNone,
			SessionDriver: SessionMemory},
		{Name: "cfgredis", ModuleName: "example.com/cfgredis", Preset: PresetRESTAPI,
			SQLDriver: SQLPostgres, ORM: OrmGORM, CacheDriver: CacheRedis,
			QueueDriver: QueueRedis, SessionDriver: SessionRedis, FilesystemDisk: DiskS3,
			EnableAuth: true},
		{Name: "cfgmysql", ModuleName: "example.com/cfgmysql", Preset: PresetMVC,
			SQLDriver: SQLMySQL, ORM: OrmBun, CacheDriver: CacheFile, QueueDriver: QueueSQL,
			SessionDriver: SessionFile, EnableAuth: true},
	}
	return append(configs, authCombinations()...)
}

// A generated project's own configuration is one file, internal/configs, and
// one typed struct: Settings, read by New and found again with From. Every
// module reads its own configuration from the environment, so a per-module
// file here would be dead code that looks like it does something.
func TestGeneratedConfigsAreOneTypedSettings(t *testing.T) {
	for _, cfg := range configCombinations() {
		t.Run(cfg.Name, func(t *testing.T) {
			root := scaffoldContractProject(t, cfg)
			dir := filepath.Join(root, "internal", "configs")

			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			if strings.Join(names, ",") != "configs.go" {
				t.Fatalf("internal/configs holds %v, want configs.go alone", names)
			}

			file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, "configs.go"), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			declared := map[string]string{}
			for _, decl := range file.Decls {
				switch decl := decl.(type) {
				case *ast.FuncDecl:
					if decl.Recv == nil {
						declared["func "+decl.Name.Name] = signature(decl.Type)
					}
				case *ast.GenDecl:
					for _, spec := range decl.Specs {
						if ts, ok := spec.(*ast.TypeSpec); ok {
							if _, ok := ts.Type.(*ast.StructType); ok {
								declared["type "+ts.Name.Name] = "struct"
							}
						}
					}
				}
			}
			for key, want := range map[string]string{
				"type Settings": "struct",
				"func New":      "(*config.Env) Settings",
				"func From":     "(context.Context) *Settings",
			} {
				if got := declared[key]; got != want {
					t.Errorf("internal/configs: %s is %q, want %q", key, got, want)
				}
			}

			if bundle := readGenerated(t, root, "bootstrap/app.go"); !strings.Contains(bundle, "app.WithSettings(configs.New)") {
				t.Error("bootstrap.App does not register the settings with app.WithSettings(configs.New)")
			}
			if main := readGenerated(t, root, "cmd/app/main.go"); !strings.Contains(main, "app.Run(bootstrap.App())") {
				t.Error("main does not run bootstrap.App()")
			}
			if boot := readGenerated(t, root, "internal/testapp/testapp.go"); !strings.Contains(boot, "apptest.WithBundle(bootstrap.App())") {
				t.Error("testapp.New does not boot bootstrap.App(), so the tests would not read the settings main does")
			}
		})
	}
}

// signature renders a function type as "(params) results", each type as it
// is written.
func signature(fn *ast.FuncType) string {
	list := func(fields *ast.FieldList) []string {
		var out []string
		if fields == nil {
			return out
		}
		for _, field := range fields.List {
			for range max(len(field.Names), 1) {
				out = append(out, exprString(field.Type))
			}
		}
		return out
	}
	return "(" + strings.Join(list(fn.Params), ", ") + ") " + strings.Join(list(fn.Results), ", ")
}

func exprString(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.StarExpr:
		return "*" + exprString(e.X)
	case *ast.SelectorExpr:
		return exprString(e.X) + "." + e.Sel.Name
	}
	return "?"
}

// envLine matches a variable .env.example sets or, commented out, documents.
var envLine = regexp.MustCompile(`(?m)^#?([A-Z][A-Z0-9_]*)=`)

// .env.example is the catalogue of what a project can set, and a catalogue
// that lists a variable nothing reads is worse than one that leaves it out:
// somebody sets it, sees no effect, and has no way to tell that it never
// could have had one. So every variable it lists, set or commented, has to be
// read — by the framework, by the CLI's dev command, or by the generated
// project's own code.
func TestEveryVariableInTheEnvExampleIsRead(t *testing.T) {
	framework := frameworkSource(t)

	for _, cfg := range configCombinations() {
		t.Run(cfg.Name, func(t *testing.T) {
			root := scaffoldContractProject(t, cfg)
			source := framework + goSource(t, root)

			var unread []string
			for _, match := range envLine.FindAllStringSubmatch(readGenerated(t, root, ".env.example"), -1) {
				if name := match[1]; !readsVariable(source, name) {
					unread = append(unread, name)
				}
			}
			slices.Sort(unread)
			if unread = slices.Compact(unread); len(unread) > 0 {
				t.Errorf(".env.example lists variables nothing reads: %s", strings.Join(unread, ", "))
			}
		})
	}
}

// readsVariable reports whether source names the variable: as a string
// literal, or — for a connection or a disk read under a prefix, DB_HOST from
// "DB" and key("HOST") — as the prefix and the suffix its reader asks for.
func readsVariable(source, name string) bool {
	if strings.Contains(source, `"`+name+`"`) {
		return true
	}
	for i, r := range name {
		if r == '_' && i > 0 &&
			strings.Contains(source, `key("`+name[i+1:]+`")`) &&
			strings.Contains(source, `"`+name[:i]+`"`) {
			return true
		}
	}
	return false
}

// frameworkSource is every non-test Go file of the module this CLI belongs
// to, outside the scaffold and the documentation snapshot, joined.
func frameworkSource(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("expected the module root above cli/: %v", err)
	}
	return goSource(t, root)
}

func goSource(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "testdata", "_scaffold", "corpus":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		b.Write(data)
		b.WriteByte('\n')
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}
