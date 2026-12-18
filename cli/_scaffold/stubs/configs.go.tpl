// Package configs is this application's configuration.
//
// Each file holds one area as a function returning config.M, reading the
// environment through config.MustEnv. All composes them into the map the
// application is built with — app.WithConfig(configs.All()) in cmd/app, and
// apptest.WithConfig(configs.All()) in a test.
//
// Nothing here is global. All reads the environment each time it is called
// and returns a fresh map, and the application keeps its own copy: read a
// setting from it with c.Config() in a handler, a.Config() in a provider, and
// config.FromContext(ctx) in a model hook, a job or a command.
package configs

import "lemmego.org/config"

// All is the application's whole configuration. Add an area here when you add
// a file for it.
func All() config.M {
	return config.M{
		"app":         App(),
		"session":     Session(),
		"filesystems": Filesystems(),
		{{- if .HasDatabase}}
		"sql": Database(),
		{{- end}}
		{{- if .HasCache}}
		"cache": Cache(),
		{{- end}}
		{{- if .HasQueue}}
		"tasker": Tasker(),
		{{- end}}
		{{- if .UsesRedis}}
		"keyvalue": KeyValue(),
		{{- end}}
		{{- if .HasModule "search"}}
		"search": Search(),
		{{- end}}
	}
}
