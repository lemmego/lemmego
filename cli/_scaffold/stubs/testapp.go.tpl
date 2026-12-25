// Package testapp boots this application in a test, the way cmd/app runs it.
package testapp

import (
	"testing"

	"lemmego.org/apptest"

	"{{.ModuleName}}/bootstrap"
	{{- if ne (printf "%s" .SQLDriver) "none"}}
	// The migrations register themselves when imported, as cmd/app imports
	// them; without this a scratch database would have nothing to migrate.
	_ "{{.ModuleName}}/internal/migrations"
	{{- end}}
)

// New boots the whole application — bootstrap.App(): every provider, the
// middleware, the routes and the error pages that ship —
{{- if eq (printf "%s" .SQLDriver) "sqlite"}}
// against a scratch SQLite database created in the test's temporary
// directory, migrated, and removed when the test ends.
{{- else if eq (printf "%s" .SQLDriver) "libsql"}}
// against the libSQL server .env.test points at, emptied and migrated before
// the test. It fails rather than skipping when that server is unreachable: a
// suite that skips and a suite that passes are the same exit code. `make
// libsql` starts one.
{{- else if eq (printf "%s" .SQLDriver) "none"}}
// with no database.
{{- else}}
// against a scratch database created on the server .env.test names,
// migrated, and dropped when the test ends. It fails rather than skipping
// when that server is unreachable: a suite that skips and a suite that
// passes are the same exit code.
{{- end}}
//
// Options add to it and override it, for this test alone:
//
//	a := testapp.New(t, apptest.WithEnv(map[string]string{"MAIL_MAILER": "log"}))
//	a := testapp.New(t, apptest.Override(func(cfg *session.Config) { … }))
func New(t *testing.T, opts ...apptest.Option) *apptest.App {
	t.Helper()
	return apptest.New(t, append([]apptest.Option{
		apptest.WithBundle(bootstrap.App()),
		{{- if eq (printf "%s" .SQLDriver) "sqlite"}}
		apptest.WithScratchSQLite(),
		{{- else if eq (printf "%s" .SQLDriver) "libsql"}}
		apptest.WithScratchLibSQL(),
		{{- else if ne (printf "%s" .SQLDriver) "none"}}
		apptest.WithScratchDB(),
		{{- end}}
	}, opts...)...)
}
