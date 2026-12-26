package mcp

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// namedImports are the framework's packages whose name is not the last
// element of their import path, with the name an import must give them.
//
// goimports writes such an import with its name, and treats one without a
// name as providing the path's last element: in an application that also
// imports lemmego.org/orm it then adds a second, named import of
// lemmego.org/connectors/orm beside the unnamed one, and the file no longer
// compiles. Written with its name, the import is left alone.
var namedImports = map[string]string{
	"lemmego.org/connectors/orm":     "ormconnector",
	"lemmego.org/connectors/gorm":    "gormconnector",
	"lemmego.org/connectors/bun":     "bunconnector",
	"lemmego.org/gpa/adapters/orm":   "gpaorm",
	"lemmego.org/gpa/adapters/gorm":  "gpagorm",
	"lemmego.org/gpa/adapters/bun":   "gpabun",
	"lemmego.org/gpa/adapters/mongo": "gpamongo",
	"lemmego.org/gpa/adapters/redis": "gparedis",
}

// reviewImportNames reports an import of a namedImports package that does
// not give its name, in every Go file of the project. It returns, for each
// import path, the directories of the packages whose non-test files import
// it, which reviewLargeLayerPackages counts.
func reviewImportNames(root string, out *reviewCodeOutput) map[string]map[string]bool {
	importers := map[string]map[string]bool{}
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			name := entry.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return nil
		}
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				continue
			}
			if !strings.HasSuffix(path, "_test.go") {
				if importers[importPath] == nil {
					importers[importPath] = map[string]bool{}
				}
				importers[importPath][filepath.Dir(path)] = true
			}
			name, named := namedImports[importPath]
			if !named || spec.Name != nil {
				continue
			}
			addReviewFinding(root, out, path, fset.Position(spec.Pos()).Line, "import-name",
				"import "+importPath+" as "+name+" \""+importPath+"\": its package is "+name+", not "+
					filepath.Base(importPath)+", and goimports adds a second import of it when the name is left off")
		}
		return nil
	})
	return importers
}
