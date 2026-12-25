package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// authCombinations is every project the compile gate builds: the auth
// overlays, which are three ORMs each with and without GPA (the overlay
// directory is chosen from exactly those two fields, so that part is the whole
// space), plus one project per frontend preset — see frontendCombinations.
func authCombinations() []ProjectConfig {
	var configs []ProjectConfig
	for _, orm := range []OrmChoice{OrmLemmego, OrmGORM, OrmBun} {
		for _, gpa := range []bool{false, true} {
			name := "auth" + string(orm)
			if gpa {
				name += "gpa"
			}
			configs = append(configs, ProjectConfig{
				Name:       name,
				ModuleName: "example.com/contracts/" + name,
				Preset:     PresetMVC,
				ORM:        orm,
				SQLDriver:  SQLSQLite,
				EnableAuth: true,
				EnableGPA:  gpa,
				// A queue as well, because auth and the queue together are
				// what emit the dashboard guard — the slices/strings imports
				// and the taskerAdmins helper exist in no other combination,
				// so without this they would never be compiled.
				QueueDriver: QueueSQL,
			})
		}
	}
	configs = append(configs, frontendCombinations()...)
	configs = append(configs, sessionCombinations()...)
	return append(configs, moduleCombinations()...)
}

// The optional modules.
//
// Two configurations rather than one per module, and that is the whole value
// of them: each overlay contributes a file to internal/plugins and a route
// callback that bootstrap/routes.go names, so a project with all of them
// compiles every overlay against every other one — which is where a
// duplicated helper, a clashing identifier or a missing import shows up.
// Eleven separate projects would each compile one overlay in isolation and
// miss exactly that.
//
// Postgres for the first, because search and the two dialect-limited modules
// are only offered there, so it is the only configuration that reaches every
// overlay. SQLite for the second, which is what `lemmego new` defaults to and
// therefore what most people will generate: it proves the eight modules that
// do not need Postgres compile without it.
func moduleCombinations() []ProjectConfig {
	everything := make([]Module, 0, len(AllModules))
	for _, spec := range AllModules {
		everything = append(everything, spec.name)
	}

	postgres := ProjectConfig{
		Name:          "modsall",
		ModuleName:    "example.com/contracts/modsall",
		Preset:        PresetMVC,
		ORM:           OrmLemmego,
		SQLDriver:     SQLPostgres,
		CacheDriver:   CacheFile,
		QueueDriver:   QueueSQL,
		SessionDriver: SessionFile,
		EnableAuth:    true,
		Modules:       everything,
	}

	// Whatever the default project can have, which withdraws search and
	// leaves the rest.
	sqlite := postgres
	sqlite.Name = "modssqlite"
	sqlite.ModuleName = "example.com/contracts/modssqlite"
	sqlite.SQLDriver = SQLSQLite
	sqlite.Modules = nil
	for _, spec := range AllModules {
		if spec.requires == nil || spec.requires(sqlite) == nil {
			sqlite.Modules = append(sqlite.Modules, spec.name)
		}
	}

	// libSQL carrying modules, which is the intersection this matrix
	// otherwise misses. The two configs above are the only ones that select
	// modules and they are postgres and sqlite; the only libSQL configs are
	// in sessionCombinations, which select none. So no combination ever
	// generated a per-module stub for libSQL, and observe_driver.go shipped
	// with no libSQL branch — emitting observe.Wrap() with no argument and no
	// import, which does not compile.
	libsql := postgres
	libsql.Name = "modslibsql"
	libsql.ModuleName = "example.com/contracts/modslibsql"
	libsql.SQLDriver = SQLLibSQL
	libsql.Modules = nil
	for _, spec := range AllModules {
		if spec.requires == nil || spec.requires(libsql) == nil {
			libsql.Modules = append(libsql.Modules, spec.name)
		}
	}

	return []ProjectConfig{postgres, sqlite, libsql}
}

// The database session driver, once per dialect.
//
// Its migration is the only stub whose SQL branches on the database, because
// scs ships a store per dialect and each reads `expiry` differently — so all
// three branches have to be compiled or two of them are only ever read. The
// provider ordering this driver depends on is also preset-independent, and
// nothing else in the matrix selects it.
func sessionCombinations() []ProjectConfig {
	configs := make([]ProjectConfig, 0, 4)
	// libsql included: its sessions migration takes the sqlite branch, which is
	// correct because libSQL is a fork of SQLite, and nothing else in the
	// matrix would compile a project whose connection block carries a "url"
	// key instead of a host and a port.
	for _, driver := range []SQLDriver{SQLSQLite, SQLMySQL, SQLPostgres, SQLLibSQL} {
		configs = append(configs, ProjectConfig{
			Name:          "sessiondb" + string(driver),
			ModuleName:    "example.com/contracts/sessiondb" + string(driver),
			Preset:        PresetMVC,
			ORM:           OrmLemmego,
			SQLDriver:     driver,
			SessionDriver: SessionDatabase,
			EnableAuth:    true,
			EnableMCP:     true,
		})
	}
	return configs
}

// generateTemplComponents runs `templ generate` when the project has .templ
// sources, and skips the case when the binary is missing.
//
// The templ overlay ships .templ files and no .go, which is correct — a
// generated _templ.go in version control is a build artifact that goes stale.
// But it means the package those files declare does not exist until templ has
// run, so `go mod tidy` on a fresh templ project fails looking for
// <module>/templates. In normal use `lemmego dev` runs `templ generate
// --watch` and this never shows; here the compiler is invoked directly, so
// the generator has to be too.
//
// Only the templ-without-Inertia preset needs it: when both are selected the
// Inertia branch wins in web.go and the templates package is never imported.
func generateTemplComponents(t *testing.T, root string) {
	t.Helper()

	sources, err := filepath.Glob(filepath.Join(root, "templates", "*.templ"))
	if err != nil || len(sources) == 0 {
		return
	}
	templcmd, err := exec.LookPath("templ")
	if err != nil {
		t.Skip("no templ binary on PATH, so a templ project cannot be compiled here")
	}

	cmd := exec.Command(templcmd, "generate")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("templ generate: %v\n%s", err, out)
	}
}

// frontendCombinations covers every frontend preset, because the matrix above
// covered none of them — it was six rows of PresetMVC on SQLite, so the only
// Go file whose *imports* vary by frontend, internal/routes/web.go, was
// compiled in exactly one shape.
//
// That is how both templ+inertia presets came to generate a project that
// could not compile: web.go.tpl imported app once per frontend condition,
// and those two presets satisfy two conditions at once. The offline checks
// could not have caught it with the preset present either — parser.ParseFile
// tolerates a duplicate import, and the unused-import check keys on the
// identifier, so one app. reference marks both copies used. Only a compiler
// sees it, so the compiler has to see every preset.
//
// PresetRESTAPI is here for the opposite reason: it is the one preset that
// emits no web routes at all, so it is the only row that proves the
// conditions degrade rather than leaving an import behind.
func frontendCombinations() []ProjectConfig {
	frontends := []FrontendPreset{
		FrontendGoTemplates,
		FrontendTempl,
		FrontendInertiaReact,
		FrontendInertiaVue,
		FrontendTemplInertiaReact,
		FrontendTemplInertiaVue,
	}

	configs := make([]ProjectConfig, 0, len(frontends)+1)
	for _, frontend := range frontends {
		name := "front" + strings.ReplaceAll(string(frontend), "_", "")
		configs = append(configs, ProjectConfig{
			Name:       name,
			ModuleName: "example.com/contracts/" + name,
			Preset:     PresetMVC,
			Frontend:   frontend,
			ORM:        OrmLemmego,
			SQLDriver:  SQLSQLite,
			EnableAuth: true,
		})
	}

	return append(configs, ProjectConfig{
		Name:       "frontrestapi",
		ModuleName: "example.com/contracts/frontrestapi",
		Preset:     PresetRESTAPI,
		ORM:        OrmLemmego,
		SQLDriver:  SQLSQLite,
		EnableAuth: true,
		// Deliberately without MCP, so the omitted branch of
		// providers.go.tpl is compiled too. Every other configuration in
		// this matrix leaves EnableMCP false as well, but saying so here is
		// what keeps it true if the default changes.
		EnableMCP: false,
	})
}

// The current user is resolved by re-reading the row each request, through the
// auth.Users the providers name: ormauth over the Lemmego ORM, and the
// scaffolded internal/repos/auth_users.go over GORM and Bun, which maps a
// stale id onto auth.ErrUserNotFound. The model implements nothing for auth,
// and nothing registers it with gob — the session holds an id, not the user.
//
// These are string checks on generated source rather than a build, so they run
// offline on every `go test`. The build is the one that would catch a type
// error, and it needs the network.
func TestGeneratedAuthProjectsResolveTheUserFromStorage(t *testing.T) {
	for _, cfg := range authCombinations() {
		t.Run(cfg.Name, func(t *testing.T) {
			root := scaffoldContractProject(t, cfg)

			providers := readGenerated(t, root, "bootstrap/providers.go")
			if strings.Contains(providers, "UserLoader") {
				t.Error("the auth provider still configures a UserLoader")
			}
			if cfg.ORM == OrmLemmego {
				if !strings.Contains(providers, "Users: ormauth.Users[models.User](),") {
					t.Error("the auth provider does not take ormauth.Users[models.User]()")
				}
			} else {
				if !strings.Contains(providers, "Users: repos.AuthUsers{},") {
					t.Error("the auth provider does not take repos.AuthUsers{}")
				}
				adapter := readGenerated(t, root, "internal/repos/auth_users.go")
				for _, want := range []string{
					"func (AuthUsers) ByID(ctx context.Context, id string) (auth.Account, error)",
					"func (AuthUsers) ByLogin(ctx context.Context, login string) (auth.Account, error)",
					"auth.ErrUserNotFound",
				} {
					if !strings.Contains(adapter, want) {
						t.Errorf("internal/repos/auth_users.go lacks %q:\n%s", want, adapter)
					}
				}
			}

			user := readGenerated(t, root, "internal/models/user.go")
			if strings.Contains(user, "gob.Register") {
				t.Error("the user model still registers itself with gob: the session stores an id, not the user")
			}
			for _, method := range []string{"GetID()", "GetUsername()", "GetPassword()"} {
				if strings.Contains(user, method) {
					t.Errorf("the user model still implements %s for auth", method)
				}
			}
		})
	}
}

// The API's /me must read the application's own type. Going through
// auth.AuthUser hands back an any, which is how the four-shaped union this
// design removes got into handlers in the first place.
func TestGeneratedAPIReadsTheUserWithATypedAccessor(t *testing.T) {
	cfg := authCombinations()[0]
	root := scaffoldContractProject(t, cfg)

	routes := readGenerated(t, root, "internal/routes/api.go")
	if !strings.Contains(routes, "auth.UserAs[*models.User](c)") {
		t.Errorf("/me does not use the typed accessor:\n%s", routes)
	}
	if strings.Contains(routes, "auth.AuthUser(") {
		t.Error("/me still reads the untyped user")
	}
}

// Parsing and gofmt cannot see a type error, which is how auth_bun_gpa shipped
// for as long as it did: its repository embedded gpa.MigratableRepository
// while the provider returned gpa.SQLRepository, and every offline check
// passed. Only a compiler catches that.
//
// It is gated because it downloads each project's dependencies. Run it before
// releasing the scaffold:
//
//	LEMMEGO_SCAFFOLD_BUILD=1 go test -run TestGeneratedAuthProjectsCompile -timeout 30m ./...
//
// Point LEMMEGO_SCAFFOLD_REPLACE at a checkout of the monorepo to build
// against the working tree instead of the pinned releases, which is the only
// way to run this before the modules it depends on are tagged:
//
//	LEMMEGO_SCAFFOLD_BUILD=1 LEMMEGO_SCAFFOLD_REPLACE=$HOME/code/lemmego go test ...
func TestGeneratedAuthProjectsCompile(t *testing.T) {
	if os.Getenv("LEMMEGO_SCAFFOLD_BUILD") == "" {
		t.Skip("set LEMMEGO_SCAFFOLD_BUILD=1 to build the generated projects")
	}
	gocmd, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go toolchain on PATH")
	}

	for _, cfg := range authCombinations() {
		t.Run(cfg.Name, func(t *testing.T) {
			t.Parallel()
			root := scaffoldContractProject(t, cfg)
			if replace := os.Getenv("LEMMEGO_SCAFFOLD_REPLACE"); replace != "" {
				replaceLocalModules(t, gocmd, root, replace)
			}
			generateTemplComponents(t, root)

			// vet rather than build: it type-checks every package, main
			// included, which is the whole point here, and it skips the link
			// step — linking six projects wants a few hundred megabytes of
			// scratch space that a working machine may not have spare.
			//
			// GOWORK=off: a workspace above the temporary directory would
			// resolve these modules from the working tree and hide exactly the
			// mismatch this test exists to find.
			for _, args := range [][]string{{"mod", "tidy"}, {"vet", "./..."}} {
				cmd := exec.Command(gocmd, args...)
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
				}
			}
		})
	}
}

// replaceLocalModules points direct and transitive Lemmego dependencies at
// the same checkout. A replacement for only the direct requirements can mix
// an unreleased provider API with a released transitive provider.
func replaceLocalModules(t *testing.T, gocmd, root, monorepo string) {
	t.Helper()
	if goMod, err := os.ReadFile(filepath.Join(monorepo, "go.mod")); err == nil && strings.Contains(string(goMod), "module lemmego.org") {
		cmd := exec.Command(gocmd, "mod", "edit", "-replace=lemmego.org="+monorepo)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GOWORK=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go mod edit unified framework: %v\n%s", err, out)
		}
		return
	}
	entries, err := os.ReadDir(monorepo)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"mod", "edit"}
	for _, entry := range entries {
		dir := filepath.Join(monorepo, entry.Name())
		gomod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(gomod), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[0] == "module" && strings.HasPrefix(fields[1], "github.com/lemmego/") {
				args = append(args, "-replace="+fields[1]+"="+dir)
				break
			}
		}
	}
	if len(args) == 2 {
		t.Fatalf("no Lemmego modules under %s", monorepo)
	}
	cmd := exec.Command(gocmd, args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod edit: %v\n%s", err, out)
	}
}

// A project with a queue and authentication gets a dashboard rule it can
// actually use. The rule must call auth.Check itself: the dashboard is
// mounted as a raw http.Handler, so no router middleware runs for it and
// nothing has looked at the cookie by the time the predicate is called.
// Without that call the user is always absent and the dashboard refuses
// everyone, including the people named in TASKER_ADMINS.
func TestGeneratedQueueDashboardIsGuarded(t *testing.T) {
	cfg := authCombinations()[0]
	cfg.QueueDriver = QueueSQL
	root := scaffoldContractProject(t, cfg)

	providers := readGenerated(t, root, "bootstrap/providers.go")
	if !strings.Contains(providers, "DashboardAuth:") {
		t.Fatalf("the queue provider has no DashboardAuth, so the dashboard is unreachable:\n%s", providers)
	}
	if !strings.Contains(providers, "auth.Check(c)") {
		t.Error("DashboardAuth does not call auth.Check, so it will refuse everyone")
	}
	if !strings.Contains(providers, "auth.UserAs[*models.User](c)") {
		t.Error("DashboardAuth does not resolve the application's user type")
	}

	env := readGenerated(t, root, ".env.example")
	if !strings.Contains(env, "TASKER_ADMINS") {
		t.Error("TASKER_ADMINS is not documented in .env.example")
	}
}

// Without authentication there is nobody to recognise, so the dashboard has
// to stay closed rather than fall open.
func TestGeneratedQueueDashboardStaysClosedWithoutAuth(t *testing.T) {
	root := scaffoldContractProject(t, ProjectConfig{
		Name:        "queuenoauth",
		ModuleName:  "example.com/contracts/queuenoauth",
		Preset:      PresetRESTAPI,
		ORM:         OrmLemmego,
		SQLDriver:   SQLSQLite,
		QueueDriver: QueueSQL,
		EnableAuth:  false,
	})

	providers := readGenerated(t, root, "bootstrap/providers.go")
	if strings.Contains(providers, "DashboardAuth:") {
		t.Error("a project with no authentication cannot express a dashboard rule")
	}
	if !strings.Contains(providers, "&queue.Provider{") {
		t.Error("the queue provider is missing entirely")
	}
}
