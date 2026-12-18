package mcp

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"lemmego.org/app"
	"lemmego.org/cache"
	_ "lemmego.org/cache/store/memory"
	"lemmego.org/db"
	sessionprovider "lemmego.org/providers/session"
	"lemmego.org/tasker/queue"
)

func TestConfigToolReturnsOneRedactedValueAndTheTree(t *testing.T) {
	application := app.Configure(app.WithEnv(map[string]string{"APP_ENV": "test", "APP_KEY": "base64:private"}))
	server := New(application)

	_, single, err := server.config(context.Background(), nil, configInput{Key: " app.Config.Key "})
	if err != nil {
		t.Fatal(err)
	}
	if single.Key != "app.Config.Key" || single.Value != Redacted {
		t.Fatalf("single config = %#v", single)
	}
	if _, env, _ := server.config(context.Background(), nil, configInput{Key: "app.config.env"}); env.Value != "test" {
		t.Fatalf("a field matched without regard to case = %#v", env)
	}
	if missing, out, _ := server.config(context.Background(), nil, configInput{Key: "nope.Config"}); out.Value != nil || !strings.Contains(toolText(missing), "not a resolved configuration") {
		t.Fatalf("an unknown key = %#v, %q", out, toolText(missing))
	}

	result, tree, err := server.config(context.Background(), nil, configInput{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(toolText(result), "configuration (secrets withheld)") {
		t.Fatalf("tree text = %q", toolText(result))
	}
	appTree := tree.Value.(map[string]any)["app.Config"].(map[string]any)
	if appTree["Key"] != Redacted || appTree["Env"] != "test" {
		t.Fatalf("redacted app config = %#v", appTree)
	}
	if strings.Contains(toolText(result), "base64:private") {
		t.Fatal("the tree's text prints APP_KEY")
	}
}

func TestAbsoluteURLRequiresBaseAndNormalizesPath(t *testing.T) {
	noBase := New(app.Configure(app.WithAppConfig(func(cfg *app.Config, _ *app.ConfigContext) { cfg.URL = "" })))
	missing, _, err := noBase.absoluteURL(context.Background(), nil, absoluteURLInput{Path: "/login"})
	if err != nil || missing == nil || !missing.IsError {
		t.Fatalf("missing base result = %#v, err = %v", missing, err)
	}

	withBase := New(app.Configure(app.WithEnv(map[string]string{"APP_URL": "https://example.test/"})))
	_, out, err := withBase.absoluteURL(context.Background(), nil, absoluteURLInput{Path: "login"})
	if err != nil {
		t.Fatal(err)
	}
	if out.URL != "https://example.test/login" {
		t.Fatalf("url = %q", out.URL)
	}
}

func TestConfigHelpersSortKeysAndFormatNestedMaps(t *testing.T) {
	if got := asString(nil); got != "" {
		t.Fatalf("nil asString = %q", got)
	}
	if got := asString(42); got != "42" {
		t.Fatalf("numeric asString = %q", got)
	}
	if got := sortedKeys(map[string]int{"z": 1, "a": 2}); !reflect.DeepEqual(got, []string{"a", "z"}) {
		t.Fatalf("sorted keys = %#v", got)
	}

	var tree strings.Builder
	writeTree(&tree, map[string]any{
		"nested": map[string]any{"value": "ok"},
		"plain":  true,
	}, 0)
	if got := tree.String(); !strings.Contains(got, "nested:\n  value: ok") || !strings.Contains(got, "plain: true") {
		t.Fatalf("tree = %q", got)
	}
}

func TestListRoutesMaterializesThenFiltersRoutes(t *testing.T) {
	application := app.Configure(app.WithRoutes([]app.RouteCallback{
		func(a app.App) {
			a.Router().Get("/healthz", func(app.Context) error { return nil })
			a.Router().Post("/clients", func(app.Context) error { return nil })
		},
	}))

	server := New(application)
	_, all, err := server.listRoutes(context.Background(), nil, listRoutesInput{})
	if err != nil {
		t.Fatal(err)
	}
	if all.Total != 2 || len(all.Routes) != 2 {
		t.Fatalf("all routes = %#v", all)
	}
	_, filtered, err := server.listRoutes(context.Background(), nil, listRoutesInput{Method: " post ", Path: "client"})
	if err != nil {
		t.Fatal(err)
	}
	if filtered.Total != 2 || len(filtered.Routes) != 1 || filtered.Routes[0].Path != "/clients" {
		t.Fatalf("filtered routes = %#v", filtered)
	}
}

func TestSchemaQueriesCoverSupportedDialects(t *testing.T) {
	for _, dialect := range []db.Dialect{db.Postgres, db.MySQL, db.SQLite} {
		tables, columns := schemaQueries(dialect)
		if tables == "" || columns == "" {
			t.Errorf("%s queries are empty", dialect)
		}
	}
	if tables, columns := schemaQueries(db.Dialect("unknown")); tables != "" || columns != "" {
		t.Fatalf("unknown dialect queries = %q, %q", tables, columns)
	}
}

func TestAppInfoAndDatabaseToolsReportUnregisteredDatabase(t *testing.T) {
	application := app.Configure(app.WithEnv(map[string]string{"APP_ENV": "test", "SESSION_DRIVER": "file", "CACHE_DRIVER": "memory", "TASKER_DRIVER": "redis"}))
	application.WithProviders([]app.Provider{&sessionprovider.Provider{}, &cache.Provider{}, &queue.Provider{}})
	app.Configs(application)
	server := New(application)

	result, info, err := server.appInfo(context.Background(), nil, emptyInput{})
	if err != nil {
		t.Fatal(err)
	}
	if info.GoVersion == "" || info.Platform == "" || info.Environment != "test" || info.Production {
		t.Fatalf("app info = %#v", info)
	}
	if info.Drivers["session"] != "file" || info.Drivers["cache"] != "memory" || info.Drivers["tasker"] != "redis" {
		t.Fatalf("drivers = %#v, want them from the resolved configurations", info.Drivers)
	}
	if !strings.Contains(toolText(result), "environment: test") {
		t.Fatalf("app info text = %q", toolText(result))
	}

	connections, connection, err := server.databaseConnections(context.Background(), nil, emptyInput{})
	if err != nil || connection.Registered || !strings.Contains(toolText(connections), "no SQL connection is registered") {
		t.Fatalf("database connections = %#v, %#v, %v", connections, connection, err)
	}

	for name, call := range map[string]func() (*sdk.CallToolResult, error){
		"schema": func() (*sdk.CallToolResult, error) {
			result, _, err := server.databaseSchema(context.Background(), nil, dbSchemaInput{})
			return result, err
		},
		"query": func() (*sdk.CallToolResult, error) {
			result, _, err := server.databaseQuery(context.Background(), nil, dbQueryInput{SQL: "SELECT 1"})
			return result, err
		},
		"migration status": func() (*sdk.CallToolResult, error) {
			result, _, err := server.migrationStatus(context.Background(), nil, emptyInput{})
			return result, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := call()
			if err != nil || result == nil || !result.IsError {
				t.Fatalf("result = %#v, err = %v", result, err)
			}
		})
	}
}

func TestRecordRuleAppendsAndRebuildsIndex(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	server := &Server{}

	first, out, err := server.recordRule(context.Background(), nil, recordRuleInput{
		Glob: "internal/handlers/**", Title: "Keep handlers thin", Note: "Move reusable work into services.",
	})
	if err != nil || first == nil || first.IsError || !out.Created {
		t.Fatalf("first record = %#v, %#v, %v", first, out, err)
	}
	second, out, err := server.recordRule(context.Background(), nil, recordRuleInput{
		Glob: "internal/handlers/**", Title: "Keep inputs separate", Note: "Put request bodies in inputs.",
	})
	if err != nil || second == nil || second.IsError || out.Created {
		t.Fatalf("second record = %#v, %#v, %v", second, out, err)
	}

	path := filepath.Join(root, out.File)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# internal/handlers", "Keep handlers thin", "Keep inputs separate"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("rule file missing %q: %s", want, body)
		}
	}
	index, err := os.ReadFile(filepath.Join(root, out.Index))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(index), "internal/handlers/**") || !strings.Contains(string(index), out.File) {
		t.Fatalf("index = %s", index)
	}
}

func TestRuleParsingHandlesEmptyAndMalformedFrontMatter(t *testing.T) {
	if got := ruleFileName("***"); got != "general.md" {
		t.Fatalf("empty rule filename = %q", got)
	}
	if got := headingFor("***"); got != "Project rules" {
		t.Fatalf("empty heading = %q", got)
	}
	if got := globsOf("no front matter\npaths:\n  - ignored/**"); len(got) != 0 {
		t.Fatalf("malformed front matter globs = %#v", got)
	}
	if got := globsOf("---\npaths:\n  - one/**\nother: value\n  - ignored/**\n---"); !reflect.DeepEqual(got, []string{"one/**"}) {
		t.Fatalf("parsed globs = %#v", got)
	}
}

func toolText(result *sdk.CallToolResult) string {
	for _, content := range result.Content {
		if text, ok := content.(*sdk.TextContent); ok {
			return text.Text
		}
	}
	return ""
}
