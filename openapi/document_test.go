package openapi

import (
	"testing"

	"lemmego.org/app"
)

func TestBuildDescribesTheRoutesUnderThePrefixes(t *testing.T) {
	routes := []app.RouteInfo{
		{Method: "GET", Path: "/api/v1/admin/boards/{board}", Handler: "example.com/app/internal/handlers/board.AdminBoardShowHandler"},
		{Method: "HEAD", Path: "/api/v1/admin/boards/{board}", Handler: "example.com/app/internal/handlers/board.AdminBoardShowHandler"},
		{Method: "POST", Path: "/api/v1/widgets/support/messages", Handler: "example.com/app/internal/handlers/support.WidgetSupportMessageStoreInvokeHandler"},
		{Method: "GET", Path: "/api/files/{path...}", Handler: "example.com/app/internal/routes.Files.func1"},
		{Method: "GET", Path: "/admin/home", Handler: "example.com/app/internal/handlers/home.AdminHomeHandler"},
	}
	doc := Build(Info{Title: "Test API", Version: "1.0.0"}, routes, "/api")

	if doc.OpenAPI != "3.1.0" || doc.Info.Title != "Test API" {
		t.Fatalf("document header = %+v", doc)
	}
	if _, ok := doc.Paths["/admin/home"]; ok {
		t.Fatal("a route outside the prefixes was documented")
	}
	show := doc.Paths["/api/v1/admin/boards/{board}"]
	if show == nil || show["get"] == nil || show["head"] != nil {
		t.Fatalf("boards path = %+v, want GET only", show)
	}
	op := show["get"]
	if op.OperationID != "AdminBoardShowHandler_get" || op.Summary != "Admin board show" {
		t.Fatalf("operation = %+v", op)
	}
	if len(op.Parameters) != 1 || op.Parameters[0].Name != "board" || op.Parameters[0].In != "path" || !op.Parameters[0].Required {
		t.Fatalf("parameters = %+v", op.Parameters)
	}
	if len(op.Tags) != 1 || op.Tags[0] != "admin" {
		t.Fatalf("tags = %v, want admin (version segment skipped)", op.Tags)
	}
	if doc.Paths["/api/v1/widgets/support/messages"]["post"].Summary != "Widget support message store" {
		t.Fatalf("invoke handler summary = %q", doc.Paths["/api/v1/widgets/support/messages"]["post"].Summary)
	}
	files := doc.Paths["/api/files/{path}"]
	if files == nil || files["get"].OperationID != "get_api_files_path" {
		t.Fatalf("a closure route = %+v, want a path-based id and the wildcard as {path}", files)
	}
}

func TestDocsAreClosedOutsideDevelopmentWithoutAHook(t *testing.T) {
	for env, want := range map[string]bool{"local": true, "development": true, "testing": true, "production": false, "staging": false, "": false} {
		if got := DevelopmentEnvironment(env); got != want {
			t.Errorf("DevelopmentEnvironment(%q) = %v, want %v", env, got, want)
		}
	}
}
