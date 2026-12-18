// Package configs is this application's own settings.
//
// The framework's modules read their own configuration — DB_*, SESSION_*,
// CACHE_* and the rest, listed in .env.example — so this holds only what is
// this application's: a variable no module reads. Add a field to Settings,
// read it in New, and document it in .env.example.
//
// main registers it with app.WithSettings(configs.New), and a test with
// apptest.WithSettings(configs.New). It is read once, before any provider
// starts, and every variable that is missing or cannot be read is reported
// together — run `go run ./cmd/app config:check` to see the list without
// starting anything. Read it back with From in a handler, a job, a command or
// a model hook, and with app.Lookup[*configs.Settings](a) in a provider.
package configs

import (
	"context"

	"lemmego.org/app"
	"lemmego.org/config"
)

// Settings is what this application reads from the environment for itself.
// The fields are filled in by New and read-only after boot.
type Settings struct {
	{{- if and .HasQueue .EnableAuth}}
	// TaskerAdmins may open the queue dashboard: TASKER_ADMINS, a
	// comma-separated list of email addresses. Empty closes it to everybody,
	// which is the safe default — the dashboard retries, cancels and deletes
	// jobs, and a queue is not something an ordinary account should clear.
	TaskerAdmins []string
	{{- end}}
	{{- if .HasModule "observe"}}
	// ObserveToken opens the observe dashboard to a request carrying it in
	// X-Observe-Token: OBSERVE_TOKEN. Empty means nobody gets in.
	ObserveToken string `secret:"true"`
	{{- end}}
}

// New reads the settings from env. A variable that must be set is read with
// env.Require, which reports it with the rest rather than failing alone.
func New(env *config.Env) Settings {
	{{- if or (and .HasQueue .EnableAuth) (.HasModule "observe")}}
	return Settings{
		{{- if and .HasQueue .EnableAuth}}
		TaskerAdmins: env.List("TASKER_ADMINS", nil),
		{{- end}}
		{{- if .HasModule "observe"}}
		ObserveToken: env.String("OBSERVE_TOKEN", ""),
		{{- end}}
	}
	{{- else}}
	return Settings{}
	{{- end}}
}

// From returns the settings of the application ctx belongs to: a request's
// c.RequestContext(), a job's or a command's context, or apptest's a.Ctx().
// It panics on a context that carries no application, which is a mistake to
// find at once rather than a default to take.
func From(ctx context.Context) *Settings {
	return app.GetFrom[*Settings](ctx)
}
