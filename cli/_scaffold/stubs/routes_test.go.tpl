package routes_test

import (
	{{- if and .EnableAuth (ne (printf "%s" .SQLDriver) "none")}}
	"bytes"
	{{- end}}
	"os"
	"testing"

	"lemmego.org/apptest"

	"{{.ModuleName}}/bootstrap"
	"{{.ModuleName}}/internal/configs"
	{{- if ne (printf "%s" .SQLDriver) "none"}}
	// The migrations register themselves when imported, as cmd/app imports
	// them; without this a scratch database would have nothing to migrate.
	_ "{{.ModuleName}}/internal/migrations"
	{{- end}}
)

// The application under test is the application that ships.
//
// apptest.New goes through app.Configure and engine.Handler — the same
// sequence Run performs before it listens. Providers run, middleware
// installs, routes mount. A harness that reassembled those pieces itself
// would drift from production, and a test that passes against a drifted
// harness is worse than no test.
//
// Importing apptest also sets BCRYPT_ROUNDS=4 for this test binary when the
// environment, .env.test or .env has not set it, so a password hashed by a
// signup or a fixture costs a millisecond rather than most of the test.

// The package migrates once rather than once per test. Every test still has
// a database of its own: a copy of one migrated database on Postgres, and on
// MySQL a database emptied after the last test with the migrations' own rows
// put back.
func TestMain(m *testing.M) { os.Exit(apptest.Main(m)) }

// Routes and nothing else: no providers, so no database, so this runs
// anywhere. Useful for routing, redirects and status codes.
//
// Parallel, as a route test can be: every apptest.App has its own
// configuration, scratch database, cache, mailer and queue, finds the
// project's files without changing directory, and the package-level
// functions (cache.Put, mail.Send, queue.Dispatch, notify.Send) reach the App
// on the context they are given. What keeps a test sequential is anything it
// changes for the whole process: t.Setenv or os.Setenv, apptest.WithChdir, a
// process-wide default it installs itself (cache.SetGlobal, slog.SetDefault,
// ratelimit.TrustProxies), the clock, or fixtures it shares with other tests
// on one database server — WithScratchLibSQL empties a shared server.
func TestTheAPIAnswersAPing(t *testing.T) {
	t.Parallel()
	a := apptest.New(t,
		apptest.WithRoutes(bootstrap.LoadRoutes()...),
	)

	a.Get("/api/ping").Send().
		AssertStatus(200).
		AssertJSONPath("message", "pong")
}

{{if eq (printf "%s" .SQLDriver) "sqlite"}}// The whole stack, against a scratch SQLite database that is created in the
// test's temporary directory, migrated, and removed when the test ends.
{{- else if eq (printf "%s" .SQLDriver) "libsql"}}// The whole stack, against the libSQL server .env.test points at, emptied
// and migrated before the test. It fails rather than skipping when that
// server is unreachable: a suite that skips and a suite that passes are the
// same exit code. `make libsql` starts one.
{{- else if eq (printf "%s" .SQLDriver) "none"}}// The whole stack: every provider, the middleware and the error pages that
// ship.
{{- else}}// The whole stack, against a real scratch database that is created, migrated
// and dropped around the test.
//
// The server comes from this application's own configuration, which under a
// test binary means .env.test. There is no separate environment variable
// naming a database, deliberately: two ways to say which server to use is two
// things that can disagree.
//
// It **fails rather than skipping** when that server is unreachable. Skipping
// looks kinder and costs more: a suite that skips and a suite that passes are
// the same exit code, so the only way to tell them apart is the clock. A test
// that needs a database and has none has not passed.
//
// So make sure .env.test points at a server you are running. The scratch
// databases are created on it and dropped when each test ends.
{{- end}}
func TestTheApplicationBootsWithEveryProvider(t *testing.T) {
	{{- if ne (printf "%s" .SQLDriver) "libsql"}}
	t.Parallel()
	{{- end}}
	a := apptest.New(t,
		// This application's settings, read the way cmd/app reads them.
		// Every App reads its own configuration, so tests can run in
		// parallel.
		apptest.WithSettings(configs.New),
		// A variable for this App alone, as if it were exported before the
		// test started — the process environment is neither read for it nor
		// written. A typed configuration can be patched the same way with
		// apptest.Override(func(cfg *session.Config) { ... }).
		apptest.WithEnv(map[string]string{"APP_NAME": "routes-test"}),
		apptest.WithProviders(bootstrap.LoadProviders()...),
		apptest.WithRoutes(bootstrap.LoadRoutes()...),
		// What cmd/app wires besides: without these CSRF, the request
		// logger and the error pages are not the ones that ship.
		apptest.WithHTTPMiddlewares(bootstrap.LoadHTTPMiddlewares()...),
		apptest.WithMiddlewares(bootstrap.LoadMiddlewares()...),
		apptest.WithErrMap(bootstrap.LoadErrMap()),
		{{- if eq (printf "%s" .SQLDriver) "sqlite"}}
		apptest.WithScratchSQLite(),
		{{- else if eq (printf "%s" .SQLDriver) "libsql"}}
		apptest.WithScratchLibSQL(),
		{{- else if ne (printf "%s" .SQLDriver) "none"}}
		apptest.WithScratchDB(),
		{{- end}}
	)

	// Through the real middleware chain this time — the session wrapper, the
	// request logger, CSRF — rather than the bare router above.
	a.Get("/api/ping").Send().
		AssertStatus(200).
		AssertJSONPath("message", "pong")

	// The application read the variable the test gave it.
	if got := a.App().Config().Name; got != "routes-test" {
		t.Errorf("APP_NAME = %q, want the test's own", got)
	}
}
{{- if and .EnableAuth (ne (printf "%s" .SQLDriver) "none")}}

// A login answers an email nobody has exactly as it answers a wrong
// password — same status, same body — so it cannot be used to find out which
// emails have accounts.
func TestALoginDoesNotSayWhichEmailsHaveAccounts(t *testing.T) {
	{{- if ne (printf "%s" .SQLDriver) "libsql"}}
	t.Parallel()
	{{- end}}
	a := apptest.New(t,
		apptest.WithSettings(configs.New),
		apptest.WithProviders(bootstrap.LoadProviders()...),
		apptest.WithRoutes(bootstrap.LoadRoutes()...),
		apptest.WithHTTPMiddlewares(bootstrap.LoadHTTPMiddlewares()...),
		apptest.WithMiddlewares(bootstrap.LoadMiddlewares()...),
		apptest.WithErrMap(bootstrap.LoadErrMap()),
		{{- if eq (printf "%s" .SQLDriver) "sqlite"}}
		apptest.WithScratchSQLite(),
		{{- else if eq (printf "%s" .SQLDriver) "libsql"}}
		apptest.WithScratchLibSQL(),
		{{- else}}
		apptest.WithScratchDB(),
		{{- end}}
	)
	a.Post("/api/register").JSON(map[string]any{
		"name": "Ada", "email": "ada@example.com",
		"password": "correct horse", "password_confirmation": "correct horse",
	}).Send().AssertStatus(200)
	a.Post("/api/login").JSON(map[string]any{"email": "ada@example.com", "password": "correct horse"}).
		Send().AssertStatus(200)

	wrongPassword := a.Post("/api/login").JSON(map[string]any{"email": "ada@example.com", "password": "wrong horse"}).Send()
	noAccount := a.Post("/api/login").JSON(map[string]any{"email": "nobody@example.com", "password": "wrong horse"}).Send()
	wrongPassword.AssertStatus(422)
	noAccount.AssertStatus(422)
	if !bytes.Equal(wrongPassword.Body, noAccount.Body) {
		t.Errorf("a wrong password answered %s and an unknown email %s", wrongPassword.Body, noAccount.Body)
	}
	if got, want := noAccount.Header.Get("Content-Type"), wrongPassword.Header.Get("Content-Type"); got != want {
		t.Errorf("an unknown email answered as %q, a wrong password as %q", got, want)
	}
}
{{- end}}
