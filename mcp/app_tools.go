package mcp

import (
	"context"
	"fmt"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"lemmego.org/app"
	"lemmego.org/db"
	"lemmego.org/session"
)

type emptyInput struct{}

// --- app-info ---------------------------------------------------------------

type appInfoOutput struct {
	GoVersion   string            `json:"go_version"`
	Environment string            `json:"environment"`
	Production  bool              `json:"production"`
	Platform    string            `json:"platform"`
	Database    string            `json:"database,omitempty"`
	Drivers     map[string]string `json:"drivers"`
	Modules     map[string]string `json:"lemmego_modules"`
}

func (s *Server) addAppInfo(server *sdk.Server) {
	sdk.AddTool(server, &sdk.Tool{
		Name: "app-info",
		Description: "Versions and wiring of this Lemmego application: Go version, environment, " +
			"the database dialect in use, the driver chosen for each subsystem, and the version " +
			"of every lemmego module it depends on. Read this before assuming an API exists — " +
			"the pinned version decides that.",
	}, s.appInfo)
}

func (s *Server) appInfo(_ context.Context, _ *sdk.CallToolRequest, _ emptyInput) (*sdk.CallToolResult, appInfoOutput, error) {
	out := appInfoOutput{
		GoVersion:   runtime.Version(),
		Environment: s.app.AppConfig().Env,
		Production:  s.app.InProduction(),
		Platform:    runtime.GOOS + "/" + runtime.GOARCH,
		Drivers:     map[string]string{},
		Modules:     lemmegoModules(),
	}
	// From the resolved configurations, so a driver is reported only for a
	// module this application actually registered.
	if cfg, ok := app.Lookup[*session.Config](s.app); ok && cfg != nil {
		out.Drivers["session"] = cfg.Driver
	}
	out.Drivers["cache"] = driverOf(s.app, "lemmego.org/cache")
	out.Drivers["tasker"] = driverOf(s.app, "lemmego.org/tasker/queue")
	// The dialect from the live connection rather than from configuration:
	// configuration says what was asked for, the connection says what answered.
	if conn, ok := db.Resolve(s.app); ok && conn != nil {
		out.Database = fmt.Sprintf("%s (connection %q)", conn.Dialect(), conn.Name())
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Go %s on %s\n", out.GoVersion, out.Platform)
	fmt.Fprintf(&b, "environment: %s (production=%t)\n", out.Environment, out.Production)
	if out.Database != "" {
		fmt.Fprintf(&b, "database: %s\n", out.Database)
	}
	b.WriteString("\ndrivers:\n")
	for _, name := range sortedKeys(out.Drivers) {
		if out.Drivers[name] != "" {
			fmt.Fprintf(&b, "  %-8s %s\n", name, out.Drivers[name])
		}
	}
	if len(out.Modules) > 0 {
		b.WriteString("\nlemmego modules:\n")
		for _, name := range sortedKeys(out.Modules) {
			fmt.Fprintf(&b, "  %-32s %s\n", name, out.Modules[name])
		}
	}
	return text(b.String()), out, nil
}

// lemmegoModules reads the versions the running binary was built against.
//
// From the build info rather than by parsing go.mod, because go.mod records
// what was requested and the build records what minimal version selection
// actually chose. An agent asking "which version am I coding against" wants
// the second one.
func lemmegoModules() map[string]string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return nil
	}
	modules := make(map[string]string)
	for _, dep := range info.Deps {
		if dep.Path == "lemmego.org" || strings.HasPrefix(dep.Path, "github.com/lemmego/") {
			version := dep.Version
			if dep.Replace != nil {
				// A replace directive means the code is not the tagged code,
				// and silently reporting the tag would be a lie an agent acts
				// on.
				version = fmt.Sprintf("%s (replaced by %s)", version, dep.Replace.Path)
			}
			modules[dep.Path] = version
		}
	}
	return modules
}

// --- config -----------------------------------------------------------------

type configInput struct {
	Key string `json:"key,omitempty" jsonschema:"a configuration's name and then its fields, dot-separated, such as session.Config.Driver or app.Config.URL; omit for every configuration"`
}

type configOutput struct {
	Key   string `json:"key,omitempty"`
	Value any    `json:"value"`
}

func (s *Server) addConfig(server *sdk.Server) {
	sdk.AddTool(server, &sdk.Tool{
		Name: "config",
		Description: "Read this application's resolved configuration, with secrets withheld: " +
			"app.Config, the application's settings and every module's typed configuration " +
			"(cache.Config, session.Config, db.Config…). Pass a configuration's name and field " +
			"path, such as session.Config.Cookie.Name, for one value, or omit it for all of them. " +
			"Values are post-resolution — defaults, .env, Configure hooks and overrides applied — " +
			"so this is what the application actually believes, not what .env says.",
	}, s.config)
}

func (s *Server) config(_ context.Context, _ *sdk.CallToolRequest, in configInput) (*sdk.CallToolResult, configOutput, error) {
	all := configTree(s.app)

	if key := strings.TrimSpace(in.Key); key != "" {
		value, ok := lookupConfig(all, key)
		if !ok {
			return text(fmt.Sprintf("%s is not a resolved configuration or field; omit the key to list them", key)),
				configOutput{Key: key}, nil
		}
		out := configOutput{Key: key, Value: value}
		if nested, ok := value.(map[string]any); ok {
			var b strings.Builder
			fmt.Fprintf(&b, "%s:\n", key)
			writeTree(&b, nested, 1)
			return text(b.String()), out, nil
		}
		return text(fmt.Sprintf("%s = %v", key, value)), out, nil
	}

	out := configOutput{Value: all}

	var b strings.Builder
	b.WriteString("configuration (secrets withheld):\n")
	writeTree(&b, all, 1)
	return text(b.String()), out, nil
}

func writeTree(b *strings.Builder, tree map[string]any, depth int) {
	indent := strings.Repeat("  ", depth)
	for _, key := range sortedKeys(tree) {
		switch typed := tree[key].(type) {
		case map[string]any:
			fmt.Fprintf(b, "%s%s:\n", indent, key)
			writeTree(b, typed, depth+1)
		default:
			fmt.Fprintf(b, "%s%s: %v\n", indent, key, typed)
		}
	}
}

// --- absolute-url -----------------------------------------------------------

type absoluteURLInput struct {
	Path string `json:"path" jsonschema:"a path such as /login or @handle"`
}

type absoluteURLOutput struct {
	URL string `json:"url"`
}

func (s *Server) addAbsoluteURL(server *sdk.Server) {
	sdk.AddTool(server, &sdk.Tool{
		Name: "absolute-url",
		Description: "Turn a path into an absolute URL using this application's configured " +
			"APP_URL, so a generated link or a test fixture points somewhere real. " +
			"APP_URL is what the application itself builds redirects and OAuth callbacks from, " +
			"which is not necessarily the host serving the request.",
	}, s.absoluteURL)
}

func (s *Server) absoluteURL(_ context.Context, _ *sdk.CallToolRequest, in absoluteURLInput) (*sdk.CallToolResult, absoluteURLOutput, error) {
	base := strings.TrimRight(s.app.AppConfig().URL, "/")
	if base == "" {
		return failure("APP_URL is not configured, so there is no base to build on"), absoluteURLOutput{}, nil
	}
	path := in.Path
	if path != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	out := absoluteURLOutput{URL: base + path}
	return text(out.URL), out, nil
}

// --- helpers ----------------------------------------------------------------

func asString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
