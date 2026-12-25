// Package load reads a project's Go source, type-checked with go/types, for
// a code generator: the typed program a generator reads instead of YAML,
// comments or reflection at run time.
//
// The packages are loaded once per run and shared by every generator that
// asks (codegen.Project.Memo). Dependencies are read from the build cache's
// export data rather than type-checked from source, so a warm load of a
// scaffolded application takes well under a second.
package load

import (
	"errors"
	"fmt"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"

	"lemmego.org/codegen"
)

// Mode is what Packages loads: each package's name, files, syntax, types and
// type information.
const Mode = packages.NeedName | packages.NeedFiles | packages.NeedSyntax |
	packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports | packages.NeedModule

// Packages loads and type-checks the project's packages matching patterns
// ("./..." when none are given), once per run.
//
// A type error in a generated file is not an error here: a file generated
// from types that have since changed is exactly what the generator is about
// to rewrite. Any other error is returned, naming the file and line.
func Packages(p *codegen.Project, patterns ...string) ([]*packages.Package, error) {
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	key := "load.Packages:" + strings.Join(patterns, " ")
	v, err := p.Memo(key, func() (any, error) {
		cfg := &packages.Config{Mode: Mode, Dir: p.Root}
		pkgs, err := packages.Load(cfg, patterns...)
		if err != nil {
			return nil, err
		}
		if err := loadErrors(p.Root, pkgs); err != nil {
			return nil, err
		}
		slices.SortFunc(pkgs, func(a, b *packages.Package) int { return strings.Compare(a.PkgPath, b.PkgPath) })
		return pkgs, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]*packages.Package), nil
}

func loadErrors(root string, pkgs []*packages.Package) error {
	var errs []error
	seen := map[string]bool{}
	packages.Visit(pkgs, nil, func(pkg *packages.Package) {
		for _, e := range pkg.Errors {
			if onlyInGeneratedFiles(root, e) || seen[e.Error()] {
				continue
			}
			seen[e.Error()] = true
			errs = append(errs, errors.New(e.Error()))
		}
	})
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("the project does not compile: %w", errors.Join(errs...))
}

// onlyInGeneratedFiles reports whether every position an error names is in
// a generated file. A type error carries its position; a compile error the
// go command reports ("-: # pkg" and then "file.go:7:3: …" lines) names its
// positions in the message, relative to the project root.
func onlyInGeneratedFiles(root string, e packages.Error) bool {
	var files []string
	if e.Pos != "" && e.Pos != "-" {
		files = append(files, positionFile(e.Pos))
	}
	for _, line := range strings.Split(e.Msg, "\n") {
		if i := strings.Index(line, ".go:"); i > 0 {
			files = append(files, line[:i+len(".go")])
		}
	}
	if len(files) == 0 {
		return false
	}
	for _, file := range files {
		if !filepath.IsAbs(file) {
			file = filepath.Join(root, file)
		}
		if !isGenerated(file) {
			return false
		}
	}
	return true
}

// positionFile is the file of a position, "file.go:12:3".
func positionFile(pos string) string {
	if i := strings.Index(pos, ".go:"); i > 0 {
		return pos[:i+len(".go")]
	}
	return pos
}

// isGenerated reports whether file's first line is a lemmego generate
// header.
func isGenerated(file string) bool {
	if !strings.HasSuffix(file, "_gen.go") {
		return false
	}
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, len(codegen.HeaderPrefix))
	n, _ := f.Read(buf)
	return string(buf[:n]) == codegen.HeaderPrefix
}

// Implementing returns the named, non-generic types declared at package level
// in pkgs that implement iface by value or by pointer, sorted by package path
// and name. A type implementing it only by pointer is reported with
// Pointer set.
func Implementing(pkgs []*packages.Package, iface *types.Interface) []Type {
	var out []Type
	for _, pkg := range pkgs {
		if pkg.Types == nil {
			continue
		}
		scope := pkg.Types.Scope()
		for _, name := range scope.Names() {
			tn, ok := scope.Lookup(name).(*types.TypeName)
			if !ok || tn.IsAlias() {
				continue
			}
			named, ok := tn.Type().(*types.Named)
			if !ok || named.TypeParams().Len() > 0 || types.IsInterface(named) {
				continue
			}
			switch {
			case types.Implements(named, iface):
				out = append(out, Type{Package: pkg.PkgPath, Name: name, Named: named})
			case types.Implements(types.NewPointer(named), iface):
				out = append(out, Type{Package: pkg.PkgPath, Name: name, Named: named, Pointer: true})
			}
		}
	}
	slices.SortFunc(out, func(a, b Type) int {
		if c := strings.Compare(a.Package, b.Package); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// Type is a named type a generator found.
type Type struct {
	Package string // import path
	Name    string
	Named   *types.Named
	// Pointer is set when only *T has the method set asked for.
	Pointer bool
}

// Interface finds the interface type named name in the package with import
// path pkgPath, among pkgs and everything they import.
func Interface(pkgs []*packages.Package, pkgPath, name string) (*types.Interface, error) {
	var found *types.Package
	packages.Visit(pkgs, nil, func(pkg *packages.Package) {
		if pkg.PkgPath == pkgPath && pkg.Types != nil {
			found = pkg.Types
		}
	})
	if found == nil {
		for _, pkg := range pkgs {
			if pkg.Types == nil {
				continue
			}
			for _, imp := range pkg.Types.Imports() {
				if imp.Path() == pkgPath {
					found = imp
				}
			}
		}
	}
	if found == nil {
		return nil, fmt.Errorf("no loaded package is or imports %s", pkgPath)
	}
	obj, ok := found.Scope().Lookup(name).(*types.TypeName)
	if !ok {
		return nil, fmt.Errorf("%s has no type %s", pkgPath, name)
	}
	iface, ok := obj.Type().Underlying().(*types.Interface)
	if !ok {
		return nil, fmt.Errorf("%s.%s is not an interface", pkgPath, name)
	}
	return iface, nil
}
