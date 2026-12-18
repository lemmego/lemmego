package provider

import (
	"strings"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/search"
)

// DefaultConfig is the search configuration with nothing set: the postgres
// engine, which needs no infrastructure an application does not already
// have, and the local addresses the other engines listen on by default.
//
// The reader lives here rather than in search, whose root is the standard
// library only.
func DefaultConfig() search.Config {
	return search.Config{
		Engine:    search.EnginePostgres,
		Meili:     search.MeiliConfig{Host: "http://127.0.0.1:7700"},
		Typesense: search.TypesenseConfig{Host: "http://127.0.0.1:8108"},
	}
}

// ConfigFromEnv reads the search configuration from SEARCH_ENGINE,
// SEARCH_PREFIX, SEARCH_MEILISEARCH_URL, SEARCH_MEILISEARCH_KEY,
// SEARCH_TYPESENSE_URL, SEARCH_TYPESENSE_SEARCH_KEY and
// SEARCH_TYPESENSE_WRITE_KEY, starting from DefaultConfig.
//
// The postgres engine's handle is not among them: no environment variable
// can name a *sql.DB, so the provider takes it from the container.
func ConfigFromEnv(env *config.Env) search.Config {
	cfg := DefaultConfig()
	cfg.Engine = strings.ToLower(env.String("SEARCH_ENGINE", cfg.Engine))
	cfg.Prefix = env.String("SEARCH_PREFIX", cfg.Prefix)
	cfg.Meili.Host = env.String("SEARCH_MEILISEARCH_URL", cfg.Meili.Host)
	cfg.Meili.APIKey = env.String("SEARCH_MEILISEARCH_KEY", cfg.Meili.APIKey)
	cfg.Typesense.Host = env.String("SEARCH_TYPESENSE_URL", cfg.Typesense.Host)
	cfg.Typesense.SearchAPIKey = env.String("SEARCH_TYPESENSE_SEARCH_KEY", cfg.Typesense.SearchAPIKey)
	cfg.Typesense.WriteAPIKey = env.String("SEARCH_TYPESENSE_WRITE_KEY", cfg.Typesense.WriteAPIKey)
	return cfg
}

// LoadConfig resolves the application's *search.Config in the configure
// phase, and reports what Build would refuse — an engine nobody registered,
// a prefix no index name can carry — with the rest of the configuration.
//
// An engine the application injects (Engine, EngineFor) is used instead,
// but the configuration is still resolved and checked: SEARCH_ENGINE naming
// something else is a mistake worth hearing about.
func (p *Provider) LoadConfig(c *app.ConfigContext) {
	cfg := app.ResolveConfig(c, "search", ConfigFromEnv, p.Configure)
	if err := validate(cfg); err != nil {
		c.Problem("search", err)
	}
}

func validate(cfg *search.Config) error {
	var problems config.Problems
	engine := strings.TrimSpace(cfg.Engine)
	if engine == "" {
		engine = search.EnginePostgres
	}
	registered := search.SupportedEngines()
	known := false
	for _, name := range registered {
		known = known || name == engine
	}
	if !known {
		problems = append(problems, config.Problem{Key: "SEARCH_ENGINE", Value: cfg.Engine,
			Reason: "no engine is registered under that name (registered: " + strings.Join(registered, ", ") +
				"); import lemmego.org/search/engines to register the ones that are not built in"})
	}
	if prefix := strings.TrimSpace(cfg.Prefix); prefix != "" {
		if err := search.ValidKey(prefix); err != nil {
			problems = append(problems, config.Problem{Key: "SEARCH_PREFIX", Value: cfg.Prefix,
				Reason: "not usable as part of an index name: " + err.Error()})
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}
