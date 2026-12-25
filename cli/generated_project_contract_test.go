package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// These checks intentionally stop at parsing and formatting. Compiling a
// generated project would require downloading its application dependencies;
// the embedded scaffold itself is the offline contract under test here.
func TestGeneratedProjectsHaveValidGoStructure(t *testing.T) {
	tests := []struct {
		name string
		cfg  ProjectConfig
	}{
		{
			name: "rest api with gorm",
			cfg: ProjectConfig{
				Name:       "contractapi",
				ModuleName: "example.com/contracts/api",
				Preset:     PresetRESTAPI,
				ORM:        OrmGORM,
			},
		},
		{
			name: "mvc react with auth",
			cfg: ProjectConfig{
				Name:       "contractreact",
				ModuleName: "example.com/contracts/react",
				Preset:     PresetMVC,
				ORM:        OrmGORM,
				EnableAuth: true,
				Frontend:   FrontendInertiaReact,
			},
		},
		{
			name: "mvc vue with bun gpa",
			cfg: ProjectConfig{
				Name:       "contractvue",
				ModuleName: "example.com/contracts/vue",
				Preset:     PresetMVC,
				ORM:        OrmBun,
				EnableAuth: true,
				EnableGPA:  true,
				Frontend:   FrontendInertiaVue,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := scaffoldContractProject(t, tt.cfg)
			assertGeneratedGoFiles(t, root)
			assertGeneratedModule(t, root, tt.cfg.ModuleName)
			if _, err := os.Stat(filepath.Join(root, "internal", "services", "doc.go")); err != nil {
				t.Fatalf("generated project is missing internal/services: %v", err)
			}
		})
	}
}

func TestGeneratedFrontendEntriesMatchRoutesAndPages(t *testing.T) {
	tests := []struct {
		name       string
		frontend   FrontendPreset
		entry      string
		page       string
		unexpected string
	}{
		{
			name:       "react",
			frontend:   FrontendInertiaReact,
			entry:      "resources/js/app.tsx",
			page:       "IndexReact",
			unexpected: "IndexVue",
		},
		{
			name:       "vue",
			frontend:   FrontendInertiaVue,
			entry:      "resources/js/app.js",
			page:       "IndexVue",
			unexpected: "IndexReact",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := ProjectConfig{
				Name:       "contract" + tt.name,
				ModuleName: "example.com/contracts/" + tt.name,
				Preset:     PresetMVC,
				ORM:        OrmGORM,
				Frontend:   tt.frontend,
			}
			root := scaffoldContractProject(t, cfg)

			rootHTML := readScaffoldFile(t, root, "resources/views/root.html")
			if !strings.Contains(rootHTML, tt.entry) {
				t.Fatalf("root template does not reference %s", tt.entry)
			}
			if strings.Contains(rootHTML, "app.tsx") != (tt.frontend == FrontendInertiaReact) {
				t.Fatalf("root template has the wrong JavaScript entry: %s", rootHTML)
			}

			routes := readScaffoldFile(t, root, "internal/routes/web.go")
			if !strings.Contains(routes, `"`+tt.page+`"`) || strings.Contains(routes, tt.unexpected) {
				t.Fatalf("routes do not select %s: %s", tt.page, routes)
			}
			extension := ".vue"
			if tt.frontend == FrontendInertiaReact {
				extension = ".tsx"
			}
			pagePath := filepath.Join(root, "resources/js/Pages", tt.page+extension)
			if _, err := os.Stat(pagePath); err != nil {
				t.Fatalf("expected frontend page %s: %v", pagePath, err)
			}
		})
	}
}

func TestGeneratedNodeManifestMatchesFrontendPreset(t *testing.T) {
	for _, frontend := range []FrontendPreset{FrontendInertiaReact, FrontendInertiaVue} {
		t.Run(string(frontend), func(t *testing.T) {
			cfg := ProjectConfig{
				Name:       "contract-node",
				ModuleName: "example.com/contracts/node",
				Preset:     PresetMVC,
				ORM:        OrmGORM,
				Frontend:   frontend,
			}
			root := scaffoldContractProject(t, cfg)

			var packageJSON struct {
				Scripts         map[string]string `json:"scripts"`
				Dependencies    map[string]string `json:"dependencies"`
				DevDependencies map[string]string `json:"devDependencies"`
			}
			data, err := os.ReadFile(filepath.Join(root, "package.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &packageJSON); err != nil {
				t.Fatalf("package.json is not valid JSON: %v", err)
			}
			if packageJSON.Scripts["build"] == "" {
				t.Fatal("package.json must define a build script")
			}
			if packageJSON.DevDependencies["@lemmego/vite"] != "^0.1.1" {
				t.Fatalf("package.json must pin @lemmego/vite at ^0.1.1: %v", packageJSON.DevDependencies)
			}
			// The build tooling is exactly the scaffold's own: a development
			// dependency nobody listed here is one the scaffold started pulling
			// in without this test being told why.
			wantDev := []string{"@lemmego/vite", "@tailwindcss/cli", "@tailwindcss/vite", "tailwindcss", "typescript", "vite"}
			if frontend == FrontendInertiaReact {
				wantDev = append(wantDev, "@types/react", "@types/react-dom", "@vitejs/plugin-react")
			} else {
				wantDev = append(wantDev, "@vitejs/plugin-vue", "@vue/server-renderer", "vue-tsc")
			}
			if got := sortedKeys(packageJSON.DevDependencies); strings.Join(got, " ") != strings.Join(sortedStrings(wantDev), " ") {
				t.Fatalf("package.json devDependencies = %v, want exactly %v", got, sortedStrings(wantDev))
			}

			vite := readScaffoldFile(t, root, "vite.config.js")
			wantEntry := "resources/js/app.js"
			if frontend == FrontendInertiaReact {
				wantEntry = "resources/js/app.tsx"
			}
			if !strings.Contains(vite, wantEntry) {
				t.Fatalf("vite config does not include %s", wantEntry)
			}
			if !strings.Contains(vite, `import lemmego from "@lemmego/vite"`) || !strings.Contains(vite, "lemmego({") {
				t.Fatalf("vite config does not use @lemmego/vite: %s", vite)
			}
			// Every plugin the config imports is one package.json declares, so
			// the asset pipeline is the one the scaffold installs and no other.
			for _, m := range viteImport.FindAllStringSubmatch(vite, -1) {
				pkg := m[1]
				if pkg == "path" {
					continue
				}
				_, dev := packageJSON.DevDependencies[pkg]
				_, dep := packageJSON.Dependencies[pkg]
				if !dev && !dep {
					t.Errorf("vite config imports %q, which package.json does not declare", pkg)
				}
			}
		})
	}
}

// viteImport matches the package a vite.config.js import statement names.
var viteImport = regexp.MustCompile(`(?m)^import\s+[^"]*\s+from\s+"([^"]+)"`)

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return sortedStrings(keys)
}

func sortedStrings(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

func scaffoldContractProject(t *testing.T, cfg ProjectConfig) string {
	t.Helper()
	root := t.TempDir()
	if err := ScaffoldProject(cfg, root); err != nil {
		t.Fatal(err)
	}
	// This is the module replacement performed by `lemmego new`, kept offline.
	renameModule(cfg.ModuleName, root)
	return root
}

func assertGeneratedGoFiles(t *testing.T, root string) {
	t.Helper()
	fset := token.NewFileSet()
	count := 0
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || filepath.Ext(path) != ".go" {
			return nil
		}
		count++
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte("{{")) {
			return fmt.Errorf("%s contains unresolved template delimiters", path)
		}
		if bytes.Contains(data, []byte("github.com/lemmego/lemmego")) {
			return fmt.Errorf("%s contains the scaffold module placeholder", path)
		}
		if _, err := parser.ParseFile(fset, path, data, parser.AllErrors); err != nil {
			return fmt.Errorf("parsing %s: %w", path, err)
		}
		if _, err := format.Source(data); err != nil {
			return fmt.Errorf("formatting %s: %w", path, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatal("generated project contains no Go files")
	}
}

func assertGeneratedModule(t *testing.T, root, moduleName string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "module "+moduleName) {
		t.Fatalf("go.mod does not declare module %s", moduleName)
	}
	bundleData, err := os.ReadFile(filepath.Join(root, "bootstrap", "app.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(bundleData, []byte("app.WithSettings(configs.New)")) {
		t.Fatal("generated app must register its own settings, configs.New, in bootstrap.App")
	}
	if err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(content, []byte("github.com/lemmego/lemmego")) {
			return fmt.Errorf("%s contains the scaffold module placeholder", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// MySQL refuses a UNIQUE index on a TEXT/BLOB column without a key length
// ("Error 1170 ... used in key specification without a key length"), so a
// scaffolded project that indexes one cannot migrate there at all. Every
// overlay had this on the users table, which made MySQL unusable for new
// projects whichever ORM was chosen.
func TestScaffoldMigrationsDoNotIndexTextColumns(t *testing.T) {
	migrations, err := filepath.Glob(filepath.Join("_scaffold", "overlays", "*", "internal", "migrations", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(migrations) == 0 {
		t.Fatal("no overlay migrations found; the glob is wrong")
	}

	// t.Text("x").Unique() and t.Text("x").Primary() are both unindexable.
	indexedText := regexp.MustCompile(`\.Text\((?:[^)]*)\)\.(Unique|Primary)\(\)`)

	for _, path := range migrations {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if match := indexedText.Find(source); match != nil {
			t.Errorf("%s indexes a TEXT column (%s); use String(name, length) so MySQL can index it",
				path, match)
		}
	}
}

// These assert on a generated project rather than on the template that
// produced it. Once a value sits behind a conditional, grepping the template
// stops proving that any project actually gets it — the string is present
// whether or not it is ever emitted.

// scaffoldForContract generates a project and returns its root.
func scaffoldForContract(t *testing.T, cfg ProjectConfig) string {
	t.Helper()
	dir := t.TempDir()
	if err := ScaffoldProject(cfg, dir); err != nil {
		t.Fatalf("ScaffoldProject() error = %v", err)
	}
	return dir
}

func readGenerated(t *testing.T, dir, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("reading %s: %v", name, err)
	}
	return string(body)
}

// With sessions disabled, an empty JWT secret meant auth.Check() could verify
// nothing and returned success: the protected area admitted anonymous visitors
// and the login page redirected everyone away. The auth module now falls back
// to APP_KEY itself (auth.Config.JwtSecret), so the scaffold must not set a
// secret of its own that could be empty.
func TestScaffoldAuthHasAJwtSecretFallback(t *testing.T) {
	dir := scaffoldForContract(t, ProjectConfig{
		ModuleName: "example.com/auth", Preset: PresetRESTAPI,
		SQLDriver: SQLSQLite, EnableAuth: true,
	})

	providers := readGenerated(t, dir, "bootstrap/providers.go")
	if strings.Contains(providers, "JwtSecret") || strings.Contains(providers, `"JWT_SECRET"`) {
		t.Error("the scaffold sets the JWT secret itself; auth.Config reads JWT_SECRET and falls back to APP_KEY")
	}
	if !strings.Contains(providers, "cfg.DisableSession = true") {
		t.Error("the REST API preset no longer turns sessions off")
	}
}

// The app reads DB_CONNECTION but the migrate command reads DB_DRIVER, so a
// missing DB_DRIVER makes `lemmego run migrate up` fail on a fresh project
// with "driver is required".
func TestScaffoldEnvSetsDBDriver(t *testing.T) {
	for _, driver := range []SQLDriver{SQLSQLite, SQLMySQL, SQLPostgres} {
		t.Run(string(driver), func(t *testing.T) {
			dir := scaffoldForContract(t, ProjectConfig{
				ModuleName: "example.com/db", Preset: PresetRESTAPI, SQLDriver: driver,
			})

			env := readGenerated(t, dir, ".env.example")
			if !regexp.MustCompile(`(?m)^DB_DRIVER=` + string(driver) + `$`).MatchString(env) {
				t.Errorf("DB_DRIVER=%s must be set, or migrations fail out of the box:\n%s", driver, env)
			}
			if !regexp.MustCompile(`(?m)^DB_CONNECTION=` + driver.ConnectionName() + `$`).MatchString(env) {
				t.Errorf("DB_CONNECTION=%s is missing:\n%s", driver.ConnectionName(), env)
			}
		})
	}
}

// A project with no database must carry no database settings at all, rather
// than settings pointing at something that is not there.
func TestScaffoldEnvOmitsDatabaseSettingsWithoutADatabase(t *testing.T) {
	dir := scaffoldForContract(t, ProjectConfig{
		ModuleName: "example.com/nodb", Preset: PresetRESTAPI, SQLDriver: SQLNone,
		CacheDriver: CacheNone, QueueDriver: QueueNone,
	})

	env := readGenerated(t, dir, ".env.example")
	if regexp.MustCompile(`(?m)^DB_`).MatchString(env) {
		t.Errorf("a project without a database carries DB_ settings:\n%s", env)
	}
}

// JWT_SECRET falls back to APP_KEY, and the catalogue shows that by leaving
// the line commented out rather than set to nothing: an empty value is unset
// today, but a line that reads as "the secret is empty" invites somebody to
// fill in a weak one.
func TestScaffoldEnvDoesNotBlankJWTSecret(t *testing.T) {
	dir := scaffoldForContract(t, ProjectConfig{
		ModuleName: "example.com/jwt", Preset: PresetRESTAPI, SQLDriver: SQLSQLite, EnableAuth: true,
	})

	env := readGenerated(t, dir, ".env.example")
	if regexp.MustCompile(`(?m)^JWT_SECRET=\s*$`).MatchString(env) {
		t.Error("JWT_SECRET must be absent or populated, never set to an empty value")
	}
}

// The template cache is populated explicitly, so something has to call
// LoadTemplates. Nothing did, which left every .gohtml render failing with
// "template ... not found in cache" — the go_templates home page and the error
// pages of every preset.
func TestScaffoldLoadsTemplatesAtStartup(t *testing.T) {
	dir := scaffoldForContract(t, ProjectConfig{
		ModuleName: "example.com/tmpl", Preset: PresetMVC, Frontend: FrontendGoTemplates,
	})

	if !strings.Contains(readGenerated(t, dir, "cmd/app/main.go"), "res.LoadTemplates") {
		t.Error("main must load the template cache, or every .gohtml render fails")
	}
}

// A browser sends "text/html,...,*/*;q=0.8". The */* in that matches a JSON
// check, so testing for JSON first served browsers a raw JSON body instead of
// the error page.
func TestScaffoldErrorPagesPreferHTML(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("_scaffold", "base", "bootstrap", "errmap.go"))
	if err != nil {
		t.Fatal(err)
	}
	html := strings.Index(string(source), "c.WantsHTML()")
	json := strings.Index(string(source), "c.WantsJSON()")
	if html < 0 {
		t.Fatal("the error handler must check WantsHTML")
	}
	if json >= 0 && json < html {
		t.Error("WantsHTML must be checked before WantsJSON, or browsers receive JSON")
	}
}

// templ generate writes the _templ.go files that make the templates directory
// a Go package. Tidying before that runs leaves the project unable to resolve
// its own import of it.
func TestTemplGenerateRunsBeforeTidy(t *testing.T) {
	source, err := os.ReadFile("new.go")
	if err != nil {
		t.Fatal(err)
	}
	generate := strings.Index(string(source), `RunCommand(dirPath, "templ", "generate")`)
	tidy := strings.Index(string(source), "installGoModules(dirPath)")
	if generate < 0 || tidy < 0 {
		t.Fatal("expected both the templ generate and the module install steps")
	}
	if generate > tidy {
		t.Error("templ generate must run before installGoModules")
	}
}

// A scaffolded Inertia entry point must typecheck.
//
// It did not: the generated app.tsx annotated createInertiaApp's setup argument
// with a hand-written {el, App, props} type that does not match Inertia's own —
// props is InertiaAppProps rather than Record<string, unknown>, and el is
// nullable in two of the three overloads — so `tsc --noEmit` failed on the first
// file of every new project. Vite strips types with esbuild and never
// typechecks, so the build passed and nobody found out until they ran tsc.
//
// Asserted on shape rather than by running tsc, which would need node and an
// npm install; the shape is what regressed and it is what this guards.
func TestScaffoldInertiaEntriesAreTypecheckable(t *testing.T) {
	for _, frontend := range []FrontendPreset{FrontendInertiaReact, FrontendTemplInertiaReact} {
		t.Run(string(frontend), func(t *testing.T) {
			root := scaffoldContractProject(t, ProjectConfig{
				Name:       "contracttsc",
				ModuleName: "example.com/contracts/tsc",
				Preset:     PresetMVC,
				ORM:        OrmGORM,
				Frontend:   frontend,
			})

			for _, entry := range []string{"resources/js/app.tsx", "resources/js/ssr.tsx"} {
				source := readScaffoldFile(t, root, entry)

				// The annotation is the bug. Inference is correct here, and any
				// hand-written stand-in for Inertia's own types will drift from
				// them again.
				if strings.Contains(source, "InertiaSetupArgs") {
					t.Errorf("%s annotates setup with a hand-written type, which does not "+
						"match Inertia's and fails tsc", entry)
				}
				// React 19 needs no React import for JSX, and an unused one is
				// an error under noUnusedLocals.
				if strings.Contains(source, `import React from "react"`) {
					t.Errorf("%s imports React for JSX, which react-jsx does not need", entry)
				}
				// A missing page must say so rather than handing Inertia
				// undefined, which surfaces as an unrelated render error.
				if !strings.Contains(source, "no page component at") {
					t.Errorf("%s resolves a missing page to undefined instead of reporting it", entry)
				}
			}

			// import.meta.glob comes from Vite's ambient types. Without them the
			// entry point fails to typecheck on its very first line.
			tsconfig := readScaffoldFile(t, root, "tsconfig.json")
			if !strings.Contains(tsconfig, `"vite/client"`) {
				t.Error("tsconfig.json does not include Vite's ambient types, so " +
					"import.meta.glob does not typecheck")
			}
		})
	}
}

// A project whose sessions live in its database imports the store for its
// dialect, and only that one. The stores register themselves on import, so a
// missing import still compiles and only fails at boot — which no compile
// gate catches.
func TestGeneratedDatabaseSessionProjectImportsItsStore(t *testing.T) {
	const prefix = "lemmego.org/providers/session/"
	for _, tt := range []struct {
		driver  SQLDriver
		session SessionDriver
		want    string
	}{
		{SQLPostgres, SessionDatabase, "postgresstore"},
		{SQLMySQL, SessionDatabase, "mysqlstore"},
		{SQLSQLite, SessionDatabase, "sqlite3store"},
		// libSQL's connection registers as SQLite.
		{SQLLibSQL, SessionDatabase, "sqlite3store"},
		{SQLPostgres, SessionFile, ""},
	} {
		t.Run(string(tt.driver)+"-"+string(tt.session), func(t *testing.T) {
			cfg := ProjectConfig{
				Name:          "contract-session",
				ModuleName:    "example.com/contracts/session",
				Preset:        PresetMVC,
				ORM:           OrmLemmego,
				SQLDriver:     tt.driver,
				SessionDriver: tt.session,
			}
			if err := validate(cfg); err != nil {
				t.Fatalf("validate refused the combination: %v", err)
			}
			root := scaffoldContractProject(t, cfg)

			path := filepath.Join(root, "bootstrap", "providers.go")
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			var stores []string
			for _, spec := range file.Imports {
				imp := strings.Trim(spec.Path.Value, `"`)
				if strings.HasPrefix(imp, prefix) && strings.HasSuffix(imp, "store") {
					if spec.Name == nil || spec.Name.Name != "_" {
						t.Errorf("%s is imported by name; it registers itself and must be a blank import", imp)
					}
					stores = append(stores, strings.TrimPrefix(imp, prefix))
				}
			}
			want := []string{}
			if tt.want != "" {
				want = []string{tt.want}
			}
			if strings.Join(stores, " ") != strings.Join(want, " ") {
				t.Fatalf("bootstrap/providers.go imports session stores %v, want %v", stores, want)
			}
			if tt.want != "" {
				// The package the project imports has to exist in this module.
				if _, err := os.Stat(filepath.Join("..", "providers", "session", tt.want)); err != nil {
					t.Fatalf("the imported store package is not in the module: %v", err)
				}
			}
		})
	}
}
