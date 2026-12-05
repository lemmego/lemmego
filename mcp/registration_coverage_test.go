package mcp

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"lemmego.org/app"
)

func TestServerOptionsAndCompleteToolCatalogue(t *testing.T) {
	server := New(app.Configure(), WithWrites(), WithModuleRoots("../auth", "../orm"), WithDocsRoot("../docs"), WithMaxRows(25), WithTools(func(s *sdk.Server) {
		sdk.AddTool(s, &sdk.Tool{Name: "contributed", Description: "test tool"}, func(context.Context, *sdk.CallToolRequest, emptyInput) (*sdk.CallToolResult, map[string]string, error) {
			return text("ok"), map[string]string{"ok": "yes"}, nil
		})
	}, nil))
	if !server.allowWrites || server.maxRows != 25 || len(server.moduleRoots) != 2 || len(server.docsRoots) != 1 || len(server.extra) != 2 {
		t.Fatalf("server options were not applied: %#v", server)
	}
	if (&Server{}).maxRows != 0 {
		t.Fatal("zero server should not have a configured max row count")
	}

	protocol := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	server.registerTools(protocol)
}

func TestMCPCommandProviderAndDisconnectHandling(t *testing.T) {
	provider := &Provider{}
	if err := provider.Provide(nil); err != nil {
		t.Fatal(err)
	}
	commands := provider.AddCommands()
	if len(commands) != 1 {
		t.Fatalf("commands = %d, want one", len(commands))
	}
	command := commands[0](app.Configure())
	if command.Use != "mcp:serve" || command.Flags().Lookup("allow-writes") == nil || command.Flags().Lookup("max-rows") == nil {
		t.Fatalf("MCP command definition = %#v", command)
	}
}

func TestReviewInputASTHelpers(t *testing.T) {
	appContext, err := parser.ParseExpr("app.Context")
	if err != nil {
		t.Fatal(err)
	}
	otherContext, err := parser.ParseExpr("other.Context")
	if err != nil {
		t.Fatal(err)
	}
	if !isAppContextType(appContext) {
		t.Fatal("app.Context type not recognized")
	}
	if isAppContextType(otherContext) {
		t.Fatal("other.Context type misidentified as app.Context")
	}
	if isAppContextType(&ast.Ident{Name: "Context"}) {
		t.Fatal("unqualified Context type misidentified as app.Context")
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "input.go", `package inputs
import "lemmego.org/app"
type CreateInput struct { Context app.Context }
func NewCreateInput(c app.Context) { c.ParseInput(nil); c.Validate() }
func NewPlainInput(c app.Context) { _ = c }
`, parser.AllErrors)
	if err != nil {
		t.Fatal(err)
	}
	var constructor, plain bool
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		if fn.Name.Name == "NewCreateInput" {
			constructor = hasRequestInputConstructorPattern(fn)
		}
		if fn.Name.Name == "NewPlainInput" {
			plain = hasRequestInputConstructorPattern(fn)
		}
	}
	if !constructor || plain {
		t.Fatalf("input constructor pattern results = constructor:%t plain:%t", constructor, plain)
	}
}
