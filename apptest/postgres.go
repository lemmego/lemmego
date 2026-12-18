package apptest

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"

	"lemmego.org/db"
	"lemmego.org/migration"

	// The Postgres driver, registered by this package rather than by the
	// test that uses it.
	//
	// Everywhere else in this monorepo registering a driver is the
	// application's choice, because the driver name comes from its
	// configuration — ormconnector and queue both say so in a drivers_test.go.
	// This package is the exception: it opens "postgres" by name itself, as
	// the implementation of a scratch-database helper somebody calls as
	// WithScratchDB. A caller cannot reasonably be expected to blank-import
	// a driver to make a harness's internals work, and a harness is linked
	// into test binaries only, so the weight it saves nobody.
	//
	// It used to arrive transitively: migration v0.2.0 blank-imported sqlite,
	// MySQL and Postgres, and v0.6.0 registers none. Without this the helper
	// reported "no postgres reachable" and every scratch-database test
	// skipped — green, and testing nothing.
	_ "github.com/lib/pq"
)

// WithScratchDB gives the test its own database, migrated and then dropped.
//
// It creates a uniquely named database on the server the application is
// already configured to use, points the application's resolved *db.Config at
// it, runs every migration registered with migration.GetMigrator, and drops
// it when the test ends. Tests therefore do not see each other's rows and can
// run in any order.
//
// **The server comes from the application's own configuration** — the exact
// connection its connector resolves from DB_*, its Configure hook and any
// Override — which under a test binary means .env.test, or what WithEnv
// overlays. See scratch_config.go. There is no separate
// environment variable naming a database, and that is the point: two ways to
// say which server to use is two things that can disagree. The previous
// APPTEST_POSTGRES_DSN did disagree, in a way worth recording, because it
// supplied host, user, password and port but not options — so a managed URL's
// sslmode=require survived into a local test server and every test panicked
// with "pq: SSL is not enabled on the server". Reading one source cannot
// produce that.
//
// **It fails rather than skipping.** The old behaviour skipped when the
// variable was unset, reasoning that `go test ./...` should not fail for
// somebody with no server running. The cost of that kindness was a suite
// reporting ok in 1.3 seconds having skipped 448 tests and run 7 — a pass
// indistinguishable from a real one except by the clock. A test that needs a
// database and has none is not a test that passed.
//
// A scratch database per test is deliberately heavier than a transaction
// rolled back at the end. It is also the only thing that tells the truth
// about a migration, a trigger, a generated column or a deferred constraint,
// which is most of what is worth testing at this layer.
//
// Scratch databases are implemented for Postgres and MySQL. The name does not
// say so because the contract is not engine-shaped — an application
// configured for another engine gets a clear failure rather than an option it
// was never allowed to call. SQLite and libSQL have their own options.
func WithScratchDB() Option {
	return func(o *options) {
		o.serverScratch = true
		o.migrate = true
	}
}

// WithScratchDBNoMigrate is WithScratchDB without running migrations, for a
// test that wants to exercise the migrator itself.
func WithScratchDBNoMigrate() Option {
	return func(o *options) {
		o.serverScratch = true
		o.migrate = false
	}
}

// WithScratchDBAdmin creates and drops the scratch database over a separate
// administrative connection, while the application still connects with its
// own configured credentials.
//
// For an application whose database role is deliberately restricted — which
// is every application that relies on row-level security, because a role
// that can create databases is usually a superuser and a superuser bypasses
// every policy. Without this the choice is between a harness that cannot
// create its scratch database and a suite in which every isolation test
// passes while proving nothing.
//
// The administrative connection does three things and then gets out of the
// way: it creates the database, it hands the application's role ownership of
// the database and of its public schema — so migrations run as the
// application and the tables end up owned by it, which is what makes FORCE
// ROW LEVEL SECURITY apply to them — and it drops the database at the end.
// Every statement the test itself makes goes over the application's own
// connection.
func WithScratchDBAdmin(dsn string) Option {
	return func(o *options) {
		o.serverScratch = true
		o.migrate = true
		o.adminDSN = dsn
	}
}

type scratchDB struct {
	adminDSN string
	name     string
	// driver is migration.DriverPostgres or migration.DriverMySQL; empty
	// reads as Postgres, which is what every scratch database was before.
	driver string
}

// setUpServerScratch creates the scratch database beside the connection cfg
// selects, migrates it, and returns the rewrite that points the connection at
// it.
func (a *App) setUpServerScratch(o *options, cfg *db.Config) func(*db.Config) {
	a.t.Helper()

	connName, conn, driver, ok := serverConnection(a.t, cfg)
	if !ok {
		return nil
	}
	if o.adminDSN != "" && driver != migration.DriverPostgres {
		// Handing a restricted role the database and its schema is how
		// Postgres row-level security stays honest; MySQL has neither the
		// policies nor the schema ownership, so there is nothing to hand over.
		a.t.Fatalf("apptest: WithScratchDBAdmin is implemented for postgres only; use WithScratchDB for %s", driver)
		return nil
	}

	// The connection that creates and drops. It is the application's own —
	// the exact connection its connector is about to open, so the two cannot
	// disagree about the server, the role or sslmode — unless a test supplied
	// a separate one, in which case the application's role is presumed unable
	// to create a database, which is the normal state for a role that does
	// not bypass row-level security.
	appDSN := serverDSN(a.t, connName, driver, conn)
	adminDSN := o.adminDSN
	if adminDSN == "" {
		adminDSN = appDSN
	}
	point := func(cfg *db.Config, name string) func(*db.Config) {
		pointAt(a.t, cfg, driver, name)
		return func(cfg *db.Config) { pointAt(a.t, cfg, driver, name) }
	}

	// Under Main, a migrated database is shared rather than built for every
	// test. Not one with a separate administrator, whose role hand-over is
	// per database, nor one left unmigrated for a test of the migrator.
	if o.migrate && o.adminDSN == "" && scratchPool.on() {
		scratch := a.sharedScratch(driver, adminDSN)
		a.t.Setenv("DB_DRIVER", driver)
		return point(cfg, scratch.name)
	}

	scratch, err := createScratchFor(driver, adminDSN)
	if err != nil {
		a.t.Fatalf("apptest: %v", err)
		return nil
	}
	a.scratch = scratch

	// Register the drop the instant the database exists, before anything that
	// can fail. Everything below — handing it over, running migrations —
	// calls t.Fatalf on failure, and Fatalf calls runtime.Goexit, so a cleanup
	// registered after this point would never be reached. A failing migration
	// would then leave a database behind on every run, and the developer
	// fixing the migration accumulates one per attempt.
	//
	// createScratch has already registered it for the interrupt handler,
	// which is the half t.Cleanup cannot do.
	a.t.Cleanup(a.tearDownScratch)

	if o.adminDSN != "" {
		if conn.Username == "" {
			a.t.Fatalf("apptest: connection %q names no role (DB_USERNAME), so there is nobody to hand the scratch database to", connName)
			return nil
		}
		if err := handOver(adminDSN, scratch.name, conn.Username); err != nil {
			a.t.Fatalf("apptest: %v", err)
			return nil
		}
	}

	rewrite := point(cfg, scratch.name)
	if o.migrate {
		// As the application, not as the administrator. The role that runs
		// a migration owns the table it creates, and FORCE ROW LEVEL
		// SECURITY subjects a table's owner — so migrating as the
		// administrator would leave every table owned by a role the
		// policies do not constrain, and the suite would prove nothing.
		a.runMigrations(driver, scratchDSN(driver, appDSN, scratch.name))
	}
	return rewrite
}

// createScratch creates a uniquely named database and records it, so that an
// interrupt can drop it even though t.Cleanup will not run.
//
// Registration happens here rather than at the call site because it must
// happen in the same breath as the CREATE: a database that exists and is not
// registered is one nothing will ever remove.
func createScratch(adminDSN string) (*scratchDB, error) {
	return createScratchFor(migration.DriverPostgres, adminDSN)
}

func createScratchFor(driver, adminDSN string) (*scratchDB, error) {
	admin, err := sql.Open(driver, adminDSN)
	if err != nil {
		return nil, fmt.Errorf("opening the configured database server: %w", err)
	}
	defer admin.Close()
	if err := admin.Ping(); err != nil {
		return nil, fmt.Errorf("the configured database server is unreachable: %w", err)
	}

	name := scratchName()
	// The identifier is generated here, not supplied, so interpolating it is
	// safe — CREATE DATABASE takes no parameters anyway.
	if _, err := admin.Exec(`CREATE DATABASE ` + quoteIdent(driver, name)); err != nil {
		return nil, fmt.Errorf("creating database %s: %w", name, err)
	}

	scratch := &scratchDB{adminDSN: adminDSN, name: name, driver: driver}
	registerScratch(scratch)
	return scratch, nil
}

func (a *App) runMigrations(driver, dsn string) {
	a.t.Helper()

	// migration.Create resolves its dialect from the DB_DRIVER environment
	// variable at the moment a migration's Up runs, defaulting to sqlite when
	// it is unset — and a project's .env is loaded relative to the working
	// directory, which under `go test ./internal/...` is the package
	// directory, not the project root. So a migration written with the
	// dialect-agnostic builder emits SQLite DDL and Postgres rejects it with
	// a syntax error near AUTOINCREMENT.
	//
	// The harness knows which database it just created, so it says so.
	// t.Setenv restores the previous value and refuses to run in a parallel
	// test, which is the correct constraint for a process-global variable.
	a.t.Setenv("DB_DRIVER", driver)

	// An empty registry is a test that boots against an empty schema and
	// fails somewhere else entirely — a 503 from a tenant lookup, a missing
	// table three calls deep. Migrations register from their package's init,
	// which a test binary runs only if something imports the package; the
	// application's main does, a test usually does not.
	if len(migration.GetMigrator().Versions) == 0 {
		a.t.Fatalf("apptest: WithScratchDB found no migrations registered; blank-import the package that registers them " +
			"(as main does), or use WithScratchDBNoMigrate for a test that wants an empty database")
	}

	db, err := sql.Open(driver, dsn)
	if err != nil {
		a.t.Fatalf("apptest: opening the scratch database: %v", err)
	}
	defer db.Close()

	m, err := migration.Init(db, driver)
	if err != nil {
		a.t.Fatalf("apptest: initialising the migrator: %v", err)
	}
	// -1 runs everything pending, which is what a fresh database needs.
	if err := m.Up(-1); err != nil {
		a.t.Fatalf("apptest: running migrations: %v", err)
	}
}

func (a *App) tearDownScratch() {
	if a.scratch == nil {
		return
	}
	// Forget it first. A failed drop is reported and left behind either way,
	// and the interrupt handler retrying a drop that has already failed once
	// would only delay the exit it is running inside.
	unregisterScratch(a.scratch)
	if err := dropScratch(a.scratch); err != nil {
		a.t.Logf("apptest: dropping %s: %v — drop it by hand", a.scratch.name, err)
	}
	a.scratch = nil
}

// scratchDSN points an administrative DSN at the scratch database, in the
// driver's own DSN form.
func scratchDSN(driver, dsn, name string) string {
	if driver == migration.DriverMySQL {
		rewritten, err := mysqlDSN(dsn, name)
		if err != nil {
			// The DSN was built or accepted moments ago by this package, so a
			// parse failure here is a bug in it rather than in the caller's
			// configuration.
			panic(fmt.Sprintf("apptest: rewriting the MySQL DSN: %v", err))
		}
		return rewritten
	}
	return dsnForDatabase(dsn, name)
}

// quoteIdent quotes a generated database name for the driver's dialect.
func quoteIdent(driver, name string) string {
	if driver == migration.DriverMySQL {
		return "`" + name + "`"
	}
	return `"` + name + `"`
}

// dsnForDatabase rewrites dbname in a key=value Postgres DSN.
func dsnForDatabase(dsn, name string) string {
	parts := parseDSN(dsn)
	parts["dbname"] = name
	pairs := make([]string, 0, len(parts))
	for key, value := range parts {
		pairs = append(pairs, key+"="+value)
	}
	return strings.Join(pairs, " ")
}

// parseDSN reads a Postgres DSN in either of the two forms lib/pq accepts and
// returns it as keyword settings.
//
// Only the keyword form was handled, and a URL was not rejected — it was
// mangled. strings.Fields on "postgres://you@host:5432/db?sslmode=disable"
// yields one field, Cut on "=" splits it at the query parameter, and the
// result was a settings map keyed on the whole URL up to "sslmode". The error
// that came back named the symptom and not the cause:
//
//	pq: unsupported sslmode "disable dbname=apptest_20a89edc8248"
//
// URL form is what anybody writes in CI, and what every other tool in this
// repo accepts, so it is supported rather than diagnosed.
func parseDSN(dsn string) map[string]string {
	if parsed, err := url.Parse(dsn); err == nil &&
		(parsed.Scheme == "postgres" || parsed.Scheme == "postgresql") {
		return urlDSNSettings(parsed)
	}

	parts := map[string]string{}
	for _, field := range strings.Fields(dsn) {
		key, value, found := strings.Cut(field, "=")
		if found {
			parts[key] = value
		}
	}
	return parts
}

// urlDSNSettings flattens a postgres:// URL into keyword settings.
func urlDSNSettings(parsed *url.URL) map[string]string {
	parts := map[string]string{}
	if host := parsed.Hostname(); host != "" {
		parts["host"] = host
	}
	if port := parsed.Port(); port != "" {
		parts["port"] = port
	}
	if parsed.User != nil {
		if user := parsed.User.Username(); user != "" {
			parts["user"] = user
		}
		if password, ok := parsed.User.Password(); ok {
			parts["password"] = password
		}
	}
	if name := strings.TrimPrefix(parsed.Path, "/"); name != "" {
		parts["dbname"] = name
	}
	// Query parameters last, so sslmode and the rest survive. Only the first
	// value of each: lib/pq takes one, and a DSN repeating a parameter is a
	// mistake rather than a list.
	for key, values := range parsed.Query() {
		if len(values) > 0 && values[0] != "" {
			parts[key] = values[0]
		}
	}
	return parts
}

func scratchName() string {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		// Only reached if the OS entropy source fails, in which case a
		// predictable name is still better than no database.
		return fmt.Sprintf("apptest_%d", os.Getpid())
	}
	return "apptest_" + hex.EncodeToString(buf)
}

// sprintf is fmt.Sprintf, named locally so the test recorder can format a
// message without importing fmt into a file that otherwise needs it only
// here.
func sprintf(format string, args ...any) string { return fmt.Sprintf(format, args...) }

// testingT is the slice of *testing.T this file needs, so pointConfigAt can be
// tested without a live server.
type testingT interface {
	Helper()
	Fatalf(format string, args ...any)
}

// handOver gives the application's role ownership of the scratch database.
//
// Both statements are needed and the second is the one that is easy to miss:
// since PostgreSQL 15 the public schema is owned by the bootstrap superuser
// and grants no CREATE to anybody, so a role that owns the database still
// cannot create a table in it. The symptom is a migration failing with
// "permission denied for schema public" on a database the role owns.
func handOver(adminDSN, name, role string) error {
	admin, err := sql.Open("postgres", adminDSN)
	if err != nil {
		return fmt.Errorf("administrative connection: %w", err)
	}
	defer admin.Close()

	// Identifiers, so they cannot be parameters. Both are ours: the name is
	// generated here and the role came from the application's own config.
	if _, err := admin.Exec(`ALTER DATABASE "` + name + `" OWNER TO "` + role + `"`); err != nil {
		return fmt.Errorf("handing %s to %s: %w", name, role, err)
	}

	inScratch, err := sql.Open("postgres", dsnForDatabase(adminDSN, name))
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", name, err)
	}
	defer inScratch.Close()

	if _, err := inScratch.Exec(`ALTER SCHEMA public OWNER TO "` + role + `"`); err != nil {
		return fmt.Errorf("handing the public schema of %s to %s: %w", name, role, err)
	}
	return nil
}
