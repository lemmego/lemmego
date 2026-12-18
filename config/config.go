// Package config reads an application's settings from the environment.
//
// Configuration belongs to an application, not to the process, and it is
// typed: each module owns a Config struct with DefaultConfig, ConfigFromEnv
// and Validate, the application its own app.Config, and a project its
// settings struct (conventionally configs.Settings, registered with
// app.WithSettings). Code reads them from the application — c.Config() and
// app.ConfigFrom(ctx) for the framework's, app.Lookup and app.GetFrom for a
// module's or the project's.
//
// The environment is the one thing that is process-wide, because it is: the
// package loads .env (or .env.test under a test binary) when it is first
// imported. Env reads it — ProcessEnv for the process, With for a per-app
// overlay — and collects every missing or unreadable variable as a Problem,
// so an application reports them all at once, before anything starts,
// instead of failing on the first.
package config

import (
	"fmt"
	"net/http"
	"strings"
)

func parseSameSite(value string) (http.SameSite, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "default", "0", "1":
		return http.SameSiteDefaultMode, nil
	case "lax", "2":
		return http.SameSiteLaxMode, nil
	case "strict", "3":
		return http.SameSiteStrictMode, nil
	case "none", "4":
		return http.SameSiteNoneMode, nil
	default:
		return http.SameSiteDefaultMode, fmt.Errorf("invalid SameSite value %q", value)
	}
}
