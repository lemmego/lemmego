package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"text/template"
)

type templateData struct {
	// ProjectConfig is embedded, so every choice and predicate on it is
	// reachable from a template as {{.CacheDriver}} or {{.HasDatabase}}.
	//
	// Nothing here may shadow one of its fields. Redeclaring SessionDriver
	// here, for instance, would shadow the embedded choice, and the template
	// would read one value while the configuration held another.
	ProjectConfig

	versions         map[string]string
	InertiaProvider  bool
	FrontendHasTempl bool
	FrontendHasReact bool
	FrontendHasVue   bool
	HasTempl         bool
}

func (td templateData) Version(pkg string) string {
	if td.versions != nil {
		if v, ok := td.versions[pkg]; ok {
			return v
		}
	}
	return "latest"
}

// ModuleRoutes names the route callback each selected module contributes.
//
// Only the modules whose example is reachable over HTTP are here. observe is
// not: it mounts its own dashboard from its provider.
//
// Listed rather than discovered, because the alternative is reflection over
// a package that does not exist yet at compile time.
func (td templateData) ModuleRoutes() []string {
	callbacks := map[Module]string{
		ModuleAuthz:     "AuthzRoutes",
		ModuleBroadcast: "BroadcastRoutes",
		ModuleI18n:      "I18nRoutes",
		ModuleMail:      "MailRoutes",
		ModuleMedia:     "MediaRoutes",
		ModuleNotify:    "NotifyRoutes",
		ModulePay:       "PayRoutes",
		ModuleRatelimit: "RatelimitRoutes",
		ModuleRbac:      "RbacRoutes",
		ModuleSearch:    "SearchRoutes",
		ModuleSeo:       "SeoRoutes",
		ModuleTenancy:   "TenancyRoutes",
	}

	var names []string
	for _, m := range td.Modules {
		if name, ok := callbacks[m]; ok {
			names = append(names, name)
		}
	}
	return names
}

// scaffoldSource bundles an fs.FS with its internal path prefix.
type scaffoldSource struct {
	fs     fs.FS
	prefix string
}

// resolveScaffoldSource returns the scaffold compiled into this binary, the
// only one the CLI generates from: a template always matches the code that
// renders it, and a scaffold change reaches users with the next tagged CLI.
func resolveScaffoldSource() scaffoldSource {
	return scaffoldSource{fs: scaffoldEmbedFS, prefix: "_scaffold"}
}

// loadVersions reads versions.json from the scaffold source.
// Returns nil if unavailable (offline), so Version() falls back to "latest".
func loadVersions(src scaffoldSource) map[string]string {
	p := path.Join(src.prefix, "stubs", "versions.json")
	data, err := fs.ReadFile(src.fs, p)
	if err != nil {
		return nil
	}
	var versions map[string]string
	if err := json.Unmarshal(data, &versions); err != nil {
		return nil
	}
	return versions
}

func ScaffoldProject(cfg ProjectConfig, destDir string) error {
	// Fill in whatever the caller left unset, so a partially populated
	// configuration scaffolds the same project as a fully specified one.
	normalize(&cfg)
	if err := validate(cfg); err != nil {
		return err
	}

	src := resolveScaffoldSource()

	td := buildTemplateData(cfg)
	td.versions = loadVersions(src)
	overlays := resolveOverlays(cfg)

	fmt.Println("> Scaffolding project...")

	if err := copyBaseFiles(destDir, src); err != nil {
		return fmt.Errorf("copying base files: %w", err)
	}

	ensureDirs(destDir,
		"internal/commands",
		"internal/handlers",
		"internal/middleware",
		"internal/models",
		"internal/plugins",
		"public",
		"storage",
		"storage/session",
	)

	for _, overlay := range overlays {
		if err := applyOverlay(overlay, destDir, src); err != nil {
			return fmt.Errorf("applying overlay %s: %w", overlay, err)
		}
	}

	if err := generateDynamicFiles(td, destDir, src); err != nil {
		return fmt.Errorf("generating dynamic files: %w", err)
	}
	if err := writeProjectMetadata(cfg, destDir); err != nil {
		return fmt.Errorf("writing project metadata: %w", err)
	}

	if err := formatGoFiles(destDir); err != nil {
		return fmt.Errorf("formatting generated code: %w", err)
	}

	return nil
}

// formatGoFiles gofmts the generated tree.
//
// Scaffold sources are written against the template module path and rewritten
// to the project's own, which reorders imports and leaves the result
// unformatted. Formatting afterwards is the only place that can know the final
// paths, and DEVELOPMENT.md requires generated projects to pass formatting.
//
// A file that fails to parse is left as it is rather than failing the whole
// scaffold: a readable broken file is easier to diagnose than an aborted
// generation.
func formatGoFiles(destDir string) error {
	return filepath.Walk(destDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if name := info.Name(); name == "node_modules" || name == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}

		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		formatted, err := format.Source(source)
		if err != nil {
			return nil
		}
		if bytes.Equal(source, formatted) {
			return nil
		}
		return os.WriteFile(path, formatted, info.Mode().Perm())
	})
}

func buildTemplateData(cfg ProjectConfig) templateData {
	normalize(&cfg)

	return templateData{
		ProjectConfig:    cfg,
		InertiaProvider:  cfg.Frontend.HasInertia(),
		HasTempl:         cfg.Frontend.HasTempl() || cfg.Preset == PresetRESTAPI,
		FrontendHasTempl: cfg.Frontend.HasTempl(),
		FrontendHasReact: cfg.Frontend == FrontendInertiaReact || cfg.Frontend == FrontendTemplInertiaReact,
		FrontendHasVue:   cfg.Frontend == FrontendInertiaVue || cfg.Frontend == FrontendTemplInertiaVue,
	}
}

func resolveOverlays(cfg ProjectConfig) []string {
	// Normalize here too rather than relying on the caller. A configuration
	// with unset fields would otherwise resolve different overlays than the
	// same configuration after ScaffoldProject filled it in.
	normalize(&cfg)

	var overlays []string

	if cfg.Preset == PresetMVC {
		overlays = append(overlays, "overlays/mvc")

		switch cfg.Frontend {
		case FrontendGoTemplates:
			overlays = append(overlays, "overlays/frontend_go_templates")
		case FrontendTempl:
			overlays = append(overlays, "overlays/frontend_templ")
		case FrontendInertiaReact:
			overlays = append(overlays, "overlays/frontend_inertia_react")
		case FrontendInertiaVue:
			overlays = append(overlays, "overlays/frontend_inertia_vue")
		case FrontendTemplInertiaReact:
			overlays = append(overlays, "overlays/frontend_templ_inertia_react")
		case FrontendTemplInertiaVue:
			overlays = append(overlays, "overlays/frontend_templ_inertia_vue")
		}
	} else {
		overlays = append(overlays, "overlays/rest_api")
	}

	// An example job and the jobs_gen.go `lemmego generate` keeps in step
	// with internal/jobs, for a project that has a queue.
	if cfg.HasQueue() {
		overlays = append(overlays, "overlays/queue")
	}

	// The auth overlay scaffolds a model, repositories and a users-table
	// migration that all resolve a database connection, so it follows the
	// database rather than the auth flag alone. validate rejects that
	// combination before reaching here; this is the second line of defence,
	// and without it the overlay name would come out as "overlays/auth_none".
	if cfg.EnableAuth && cfg.HasDatabase() {
		overlay := "overlays/auth_" + string(cfg.ORM)
		if cfg.EnableGPA {
			overlay += "_gpa"
		}
		overlays = append(overlays, overlay)
	}

	// Last, and after the auth overlay rather than before it: a module
	// overlay may ship a policy or a notification that refers to the user
	// model the auth overlay writes, and the later overlay wins where two
	// name the same path. Modules is sorted by normalize, so the order here
	// is the same on every run.
	for _, m := range cfg.Modules {
		overlays = append(overlays, "overlays/mod_"+string(m))
	}

	return overlays
}

func copyBaseFiles(destDir string, src scaffoldSource) error {
	root := path.Join(src.prefix, "base")

	return fs.WalkDir(src.fs, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		relPath := strings.TrimPrefix(p, root+"/")
		if relPath == root || relPath == "" {
			return nil
		}

		destPath := filepath.Join(destDir, filepath.FromSlash(relPath))

		if d.IsDir() {
			return os.MkdirAll(destPath, 0755)
		}

		data, err := fs.ReadFile(src.fs, p)
		if err != nil {
			return err
		}

		if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
			return err
		}

		return os.WriteFile(destPath, data, 0644)
	})
}

func applyOverlay(overlayPath string, destDir string, src scaffoldSource) error {
	root := path.Join(src.prefix, overlayPath)

	// An overlay that was named but is not in the scaffold is a naming bug —
	// the auth overlay path is assembled from the SQL layer. Ignoring it
	// produced a project missing its models, repositories and migrations that
	// still scaffolded, formatted, and reported success; the failure surfaced
	// much later as compile errors pointing somewhere else.
	if _, err := fs.Stat(src.fs, root); err != nil {
		return fmt.Errorf("overlay %s is not present in this scaffold: %w", overlayPath, err)
	}

	return fs.WalkDir(src.fs, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		relPath := strings.TrimPrefix(p, root+"/")
		if relPath == root || relPath == "" {
			return nil
		}

		destPath := filepath.Join(destDir, filepath.FromSlash(relPath))

		if d.IsDir() {
			return os.MkdirAll(destPath, 0755)
		}

		data, err := fs.ReadFile(src.fs, p)
		if err != nil {
			return err
		}

		if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
			return err
		}

		return os.WriteFile(destPath, data, 0644)
	})
}

func generateDynamicFiles(td templateData, destDir string, src scaffoldSource) error {
	// A subsystem the project left out contributes no file. The file is
	// omitted by not naming it here, which is how the frontend and node stubs
	// already work. There is one configuration file, internal/configs, for
	// the application's own settings: every module reads its own from the
	// environment, and .env.example lists them.
	stubs := map[string]string{
		"bootstrap/providers.go":             "providers.go.tpl",
		"bootstrap/routes.go":                "routes_bootstrap.go.tpl",
		"bootstrap/middleware.go":            "middleware.go.tpl",
		"internal/plugins/linked_plugins.go": "linked_plugins.go.tpl",
		"internal/configs/configs.go":        "configs.go.tpl",
		"internal/routes/api.go":             "api.go.tpl",
		"cmd/app/main.go":                    "main.go.tpl",
		"go.mod":                             "go.mod.tpl",
		".env.example":                       "env.example.tpl",
	}

	if td.Preset == PresetMVC {
		stubs["internal/routes/web.go"] = "web.go.tpl"
	}
	// One example test, so a generated project has a model for testing a
	// handler and a visible signal that apptest exists.
	stubs["internal/routes/routes_test.go"] = "routes_test.go.tpl"
	// One place a test boots the whole application from: bootstrap.App() on
	// a scratch database, so each test is testapp.New(t).
	stubs["internal/testapp/testapp.go"] = "testapp.go.tpl"
	// A factory for the user the auth overlay scaffolds, which the example
	// test creates and signs in.
	if td.EnableAuth && td.HasDatabase() {
		stubs["internal/factories/user.go"] = "user_factory.go.tpl"
		// Where remember-me tokens are kept, from auth's own DDL.
		stubs["internal/migrations/20250903034030_create_remember_tokens_table.go"] = "remember_tokens_migration.go.tpl"
	}
	// The generated files are checked fresh by `go test ./...`, so a stale
	// one fails the suite rather than only `lemmego generate --check` in CI.
	stubs["bootstrap/generated_test.go"] = "generated_test.go.tpl"
	// Health endpoints, for every preset. api ships the handlers and
	// registers no routes, so without this a deployed project has no path to
	// point a container platform's health check at.
	stubs["internal/routes/health.go"] = "health.go.tpl"
	// The sessions table, only when the sessions live in it. Its column types
	// differ per dialect — each stores expiry its own way — and the migration
	// picks them for the database being migrated, with migration.SQLFor.
	if td.SessionDriver == SessionDatabase {
		stubs["internal/migrations/20250903034100_create_sessions_table.go"] = "sessions_migration.go.tpl"
	}
	// A module that creates a table ships its migration here rather than in
	// its overlay, because an overlay file is copied verbatim and the DDL
	// differs per dialect.
	if td.HasModule("notify") {
		stubs["internal/migrations/20261110000000_create_notifications_table.go"] = "notifications_migration.go.tpl"
	}
	// With auth, the user model is a notification recipient as it is: a
	// file of its own beside the model the auth overlay writes, as tenancy's
	// principal is, so regenerating the model keeps it.
	if td.HasModule("notify") && td.EnableAuth && td.HasDatabase() {
		stubs["internal/models/user_notifiable.go"] = "user_notifiable.go.tpl"
	}
	// One authz provider however many sources of rules there are. A stub
	// rather than an overlay file because typed policies and database-backed
	// permissions register into the same registry, and which of them are
	// present is the configuration's answer rather than one overlay's.
	if td.HasModule("authz") || td.HasModule("rbac") {
		stubs["internal/plugins/authz.go"] = "authz.go.tpl"
	}
	// The rbac tables, from the module's own statement generator so there is
	// no second copy of the schema here.
	if td.HasModule("rbac") {
		stubs["internal/migrations/20261113000000_create_rbac_tables.go"] = "rbac_migration.go.tpl"
	}
	if td.HasModule("search") {
		stubs["internal/migrations/20261112000000_create_notes_table.go"] = "notes_migration.go.tpl"
	}
	if td.HasModule("pay") {
		stubs["internal/migrations/20261111000000_create_subscriptions_table.go"] = "subscriptions_migration.go.tpl"
	}

	if td.Frontend.HasNodeDeps() {
		stubs["pnpm-workspace.yaml"] = "pnpm-workspace.yaml.tpl"
		stubs["package.json"] = "package.json.tpl"
		stubs["tsconfig.json"] = "tsconfig.json.tpl"
		stubs["vite.config.js"] = "vite.config.js.tpl"
	}
	// The hook or the composable over the broadcast client, whichever this
	// project can compile: each imports its own framework, and tsconfig.json
	// typechecks everything under resources/js — so a Vue project given the
	// React file fails to typecheck, in a file nobody touched. The client
	// itself imports nothing and ships in the overlay for every frontend.
	//
	// Both are written to the same path, so an application imports
	// ./useBroadcast and a framework is a different file rather than a
	// different call.
	switch {
	case td.HasModule("broadcast") && td.FrontendHasReact:
		stubs["resources/js/lib/useBroadcast.ts"] = "use_broadcast.ts.tpl"
	case td.HasModule("broadcast") && td.FrontendHasVue:
		stubs["resources/js/lib/useBroadcast.ts"] = "use_broadcast_vue.ts.tpl"
	}
	if td.InertiaProvider {
		// Tells Inertia's types that a validation error is a []string, which
		// is what this framework flashes. Without it the generated forms are
		// correct at runtime and rejected by tsc. See the file's own comment.
		stubs["resources/js/inertia-env.d.ts"] = "inertia-env.d.ts.tpl"
	}

	stubsDir := path.Join(src.prefix, "stubs")

	for destRelPath, stubRelPath := range stubs {
		stubFullPath := path.Join(stubsDir, stubRelPath)
		tmplData, err := fs.ReadFile(src.fs, stubFullPath)
		if err != nil {
			return fmt.Errorf("reading stub %s: %w", stubFullPath, err)
		}

		tmpl, err := template.New(stubRelPath).Parse(string(tmplData))
		if err != nil {
			return fmt.Errorf("parsing template %s: %w", stubRelPath, err)
		}

		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, td); err != nil {
			return fmt.Errorf("executing template %s: %w", stubRelPath, err)
		}

		destPath := filepath.Join(destDir, filepath.FromSlash(destRelPath))
		if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
			return err
		}

		if err := os.WriteFile(destPath, buf.Bytes(), 0644); err != nil {
			return fmt.Errorf("writing %s: %w", destRelPath, err)
		}
	}

	// The auth.Users a GORM or Bun project signs in through, the file
	// `lemmego gen auth-adapter` writes. The Lemmego ORM needs none: the
	// providers name ormauth.Users[models.User]().
	if td.EnableAuth && td.HasDatabase() && td.ORM != OrmLemmego {
		flavor := string(td.ORM)
		if td.UseGPA() {
			flavor = "gpa"
		}
		source, err := scaffoldAuthAdapter(flavor)
		if err != nil {
			return err
		}
		destPath := filepath.Join(destDir, "internal", "repos", authAdapterFile)
		if err := os.WriteFile(destPath, source, 0644); err != nil {
			return fmt.Errorf("writing internal/repos/%s: %w", authAdapterFile, err)
		}
	}

	return nil
}

func hasNodeDeps(cfg ProjectConfig) bool {
	return cfg.Preset == PresetMVC && cfg.Frontend.HasNodeDeps()
}

func hasTemplGenerate(cfg ProjectConfig) bool {
	return cfg.Preset == PresetMVC && cfg.Frontend.HasTempl()
}

func ensureDirs(destDir string, dirs ...string) {
	for _, dir := range dirs {
		os.MkdirAll(filepath.Join(destDir, dir), 0755)
	}
}
