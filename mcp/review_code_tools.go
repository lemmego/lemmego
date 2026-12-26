package mcp

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type reviewCodeInput struct {
	Root string `json:"root,omitempty" jsonschema:"project root to inspect; defaults to the current working directory"`
}

type reviewCodeFinding struct {
	Path    string `json:"path"`
	Line    int    `json:"line,omitempty"`
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

type reviewCodeOutput struct {
	Root     string              `json:"root"`
	Findings []reviewCodeFinding `json:"findings"`
	// Warnings are worth acting on and not wrong: a caller that fails on any
	// finding is not failed by one, which is why they are kept apart.
	Warnings []reviewCodeFinding `json:"warnings"`
}

var handlerActionSuffixes = []string{
	"IndexHandler", "CreateHandler", "ShowHandler", "StoreHandler",
	"EditHandler", "UpdateHandler", "DeleteHandler", "InvokeHandler",
}

var reviewLayerFiles = map[string]func(string) bool{
	"handlers": func(name string) bool {
		return name == "doc.go" || strings.HasSuffix(name, "_handlers.go") || strings.HasSuffix(name, "_handler.go")
	},
	"models": func(name string) bool { return strings.HasSuffix(name, ".go") },
	"repos": func(name string) bool {
		return strings.HasSuffix(name, "_repo.go") || strings.HasSuffix(name, "_repository.go")
	},
	"repositories": func(name string) bool {
		return strings.HasSuffix(name, "_repo.go") || strings.HasSuffix(name, "_repository.go")
	},
	"services": func(name string) bool { return name == "doc.go" || strings.HasSuffix(name, "_service.go") },
	"inputs":   func(name string) bool { return strings.HasSuffix(name, "_input.go") },
	// Response structs, named for what they describe: dto/articles/article.go.
	"dto": func(name string) bool { return strings.HasSuffix(name, ".go") },
}

var standardInternalDirectories = map[string]bool{
	"handlers": true, "models": true, "repos": true, "repositories": true,
	"services": true, "inputs": true, "routes": true, "middleware": true,
	"migrations": true, "commands": true, "configs": true, "plugins": true,
	"policies": true, "views": true, "providers": true, "dto": true,
}

func (s *Server) addReviewCode(server *sdk.Server) {
	sdk.AddTool(server, &sdk.Tool{
		Name: "review-code",
		Description: "Check a Lemmego project's predictable internal layout: resourceful versus invokable handler names, " +
			"one handler kind per file, helper functions kept out of handler files, 40-line function limits in " +
			"handlers/models/repos/services/inputs/dto, typed request validation through c.Validate[T](), " +
			"layer-specific filenames, nested Go package folders in handlers/services/inputs/models/dto/repos, layer packages grown too large to rebuild quickly (a warning), custom internal directories, " +
			"and imports of framework packages whose name is not their path's last element (ormconnector) written without that name. " +
			"Pass a project root or omit it to inspect the current working directory. This reports findings; it does not edit files.",
	}, s.reviewCode)
}

func (s *Server) reviewCode(_ context.Context, _ *sdk.CallToolRequest, in reviewCodeInput) (*sdk.CallToolResult, reviewCodeOutput, error) {
	root := strings.TrimSpace(in.Root)
	if root == "" {
		var err error
		root, err = os.Getwd()
		if err != nil {
			return failure("cannot determine project root: %v", err), reviewCodeOutput{}, nil
		}
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return failure("cannot resolve project root: %v", err), reviewCodeOutput{}, nil
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return failure("project root %q is not a readable directory", root), reviewCodeOutput{}, nil
	}

	out := reviewCodeOutput{Root: root, Findings: []reviewCodeFinding{}, Warnings: []reviewCodeFinding{}}
	importers := reviewImportNames(root, &out)
	internal := filepath.Join(root, "internal")
	if _, err := os.Stat(internal); err == nil {
		s.reviewInternalDirectories(root, internal, &out)
		reviewLargeLayerPackages(root, internal, importers, &out)
		for layer := range reviewLayerFiles {
			layerPath := filepath.Join(internal, layer)
			if _, err := os.Stat(layerPath); err == nil {
				s.reviewLayer(root, layerPath, layer, &out)
			}
		}
	}
	sort.Slice(out.Findings, func(i, j int) bool {
		if out.Findings[i].Path != out.Findings[j].Path {
			return out.Findings[i].Path < out.Findings[j].Path
		}
		if out.Findings[i].Line != out.Findings[j].Line {
			return out.Findings[i].Line < out.Findings[j].Line
		}
		return out.Findings[i].Rule < out.Findings[j].Rule
	})

	var b strings.Builder
	if len(out.Findings) == 0 {
		fmt.Fprintf(&b, "review-code: no findings in %s\n", root)
	} else {
		fmt.Fprintf(&b, "review-code: %d finding(s) in %s\n", len(out.Findings), root)
		writeReviewFindings(&b, out.Findings)
	}
	if len(out.Warnings) > 0 {
		fmt.Fprintf(&b, "review-code: %d warning(s)\n", len(out.Warnings))
		writeReviewFindings(&b, out.Warnings)
	}
	return text(b.String()), out, nil
}

func writeReviewFindings(b *strings.Builder, findings []reviewCodeFinding) {
	for _, finding := range findings {
		if finding.Line > 0 {
			fmt.Fprintf(b, "  %s:%d [%s] %s\n", finding.Path, finding.Line, finding.Rule, finding.Message)
		} else {
			fmt.Fprintf(b, "  %s [%s] %s\n", finding.Path, finding.Rule, finding.Message)
		}
	}
}

func (s *Server) reviewInternalDirectories(root, internal string, out *reviewCodeOutput) {
	entries, err := os.ReadDir(internal)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() && !standardInternalDirectories[entry.Name()] {
			addReviewFinding(root, out, filepath.Join(internal, entry.Name()), 0, "internal-directory",
				"custom internal package directory; move this code into internal/services/ or an existing layer directory")
		}
	}
}

// maxFunctionLines is the longest function review-code accepts in a layer
// directory, counting the signature and the closing brace. It was 20, which on
// FeatureShark flagged 360 functions whose median was 26 lines, so the finding
// marked ordinary code rather than the functions worth splitting.
const maxFunctionLines = 40

// resourceLayers may contain nested packages beneath their configured layer
// root — internal/repos/feedback/, internal/handlers/admin/accounts/. Every
// directory segment is a Go package name and files declare the name of the
// package directory they are in. Models may nest, but nothing recommends it:
// models relate to each other, and models in packages of their own import
// each other in a cycle. Routes, middleware and migrations stay flat.
var resourceLayers = map[string]bool{
	"handlers": true, "services": true, "inputs": true, "models": true, "dto": true,
	"repos": true, "repositories": true,
}

func reviewLayerDirectory(root, dir, layer, path string, out *reviewCodeOutput) error {
	if path == dir {
		return nil
	}
	rel, _ := filepath.Rel(dir, path)
	if !resourceLayers[layer] {
		addReviewFinding(root, out, path, 0, "nested-layer-directory",
			nestedLayerMessage(layer))
		return filepath.SkipDir
	}
	for _, segment := range strings.Split(filepath.ToSlash(rel), "/") {
		if !validResourcePackageName(segment) {
			addReviewFinding(root, out, path, 0, "resource-directory-name",
				"name each nested folder as a valid lowercase Go package: letters and digits, no underscores or keywords (helpcenter, not help_center)")
			return filepath.SkipDir
		}
	}
	return nil
}

func validResourcePackageName(name string) bool {
	if !token.IsIdentifier(name) || token.Lookup(name).IsKeyword() {
		return false
	}
	for index, char := range name {
		if (char < 'a' || char > 'z') && (char < '0' || char > '9' || index == 0) {
			return false
		}
	}
	return true
}

func nestedLayerMessage(layer string) string {
	return "keep layer files directly in internal/" + layer + "; move reusable behavior to internal/services/"
}

// reviewResourcePackage checks that a file in a resource folder declares the
// folder's name as its package, which is what an import of it is called.
func reviewResourcePackage(root, dir, path string, file *ast.File, out *reviewCodeOutput) {
	folder := filepath.Dir(path)
	if folder == dir {
		return
	}
	if want := filepath.Base(folder); file.Name.Name != want {
		addReviewFinding(root, out, path, 0, "resource-package",
			fmt.Sprintf("a file in a resource folder declares package %s, not %s", want, file.Name.Name))
	}
}

func (s *Server) reviewLayer(root, dir, layer string, out *reviewCodeOutput) {
	walker := func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			addReviewFinding(root, out, path, 0, "read-error", walkErr.Error())
			return nil
		}
		if info.IsDir() {
			return reviewLayerDirectory(root, dir, layer, path, out)
		}
		name := info.Name()
		if !strings.HasSuffix(name, ".go") {
			addReviewFinding(root, out, path, 0, "layer-file",
				"layer directories contain Go source and tests only; move this file to the appropriate package")
			return nil
		}
		if strings.HasSuffix(name, "_test.go") {
			return nil
		}
		if !reviewLayerFiles[layer](name) {
			addReviewFinding(root, out, path, 0, "layer-file-name",
				"filename does not match the "+layer+" layer convention; use a layer-specific filename and keep tests in *_test.go")
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.AllErrors)
		if err != nil {
			addReviewFinding(root, out, path, 0, "parse-error", err.Error())
			return nil
		}
		reviewResourcePackage(root, dir, path, file, out)
		if layer == "handlers" {
			reviewHandlerFile(root, path, fset, file, out)
		}
		if layer == "inputs" {
			reviewInputFile(root, path, fset, file, out)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			fn, ok := node.(*ast.FuncDecl)
			if !ok {
				return true
			}
			start := fset.Position(fn.Pos()).Line
			end := fset.Position(fn.End()).Line
			if end-start+1 > maxFunctionLines {
				addReviewFinding(root, out, path, start, "function-length",
					fmt.Sprintf("%s is %d lines; refactor functions in internal/%s to %d lines or fewer", fn.Name.Name, end-start+1, layer, maxFunctionLines))
			}
			return false
		})
		return nil
	}
	_ = filepath.Walk(dir, walker)
}

func reviewInputFile(root, path string, fset *token.FileSet, file *ast.File, out *reviewCodeOutput) {
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			typeSpec, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			structType, ok := typeSpec.Type.(*ast.StructType)
			if !ok {
				continue
			}
			for _, field := range structType.Fields.List {
				if !isAppContextType(field.Type) {
					continue
				}
				addReviewFinding(root, out, path, fset.Position(field.Pos()).Line, "input-context",
					"request input stores app.Context; pass it to Validate(app.Context) and use c.Validate[Input]()")
			}
		}
	}

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "New") || !strings.HasSuffix(fn.Name.Name, "Input") {
			continue
		}
		if hasRequestInputConstructorPattern(fn) {
			addReviewFinding(root, out, path, fset.Position(fn.Pos()).Line, "input-constructor",
				"constructor duplicates request binding and validation; call c.Validate[Input]() from the handler")
		}
	}
}

func isAppContextType(expr ast.Expr) bool {
	selector, ok := expr.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "Context" {
		return false
	}
	qualifier, ok := selector.X.(*ast.Ident)
	return ok && qualifier.Name == "app"
}

func hasRequestInputConstructorPattern(fn *ast.FuncDecl) bool {
	if fn.Type.Params == nil || fn.Body == nil {
		return false
	}
	hasContextArg := false
	for _, field := range fn.Type.Params.List {
		if isAppContextType(field.Type) {
			hasContextArg = true
			break
		}
	}
	if !hasContextArg {
		return false
	}
	hasParse := false
	hasValidate := false
	ast.Inspect(fn.Body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch selector.Sel.Name {
		case "ParseInput":
			hasParse = true
		case "Validate":
			if len(call.Args) == 0 {
				hasValidate = true
			}
		}
		return true
	})
	return hasParse && hasValidate
}

func reviewHandlerFile(root, path string, fset *token.FileSet, file *ast.File, out *reviewCodeOutput) {
	resourceful := 0
	invokable := 0
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		allowed := false
		for _, suffix := range handlerActionSuffixes {
			if strings.HasSuffix(fn.Name.Name, suffix) {
				allowed = true
				if suffix == "InvokeHandler" {
					invokable++
				} else {
					resourceful++
				}
				break
			}
		}
		line := fset.Position(fn.Pos()).Line
		if !allowed {
			addReviewFinding(root, out, path, line, "handler-method",
				fmt.Sprintf("%s is not a resourceful action or InvokeHandler; move helpers to models, repos, or services", fn.Name.Name))
		}
	}
	if resourceful > 0 && invokable > 0 {
		addReviewFinding(root, out, path, 0, "handler-kind",
			"handler file mixes resourceful actions and InvokeHandler; split it into resourceful and invokable handler files")
	}
	if invokable > 1 {
		addReviewFinding(root, out, path, 0, "handler-kind",
			"an invokable handler file must contain exactly one InvokeHandler method")
	}
}

func addReviewFinding(root string, out *reviewCodeOutput, path string, line int, rule, message string) {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		rel = path
	}
	out.Findings = append(out.Findings, reviewCodeFinding{
		Path: filepath.ToSlash(rel), Line: line, Rule: rule, Message: message,
	})
}
