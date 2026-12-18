package provider

// ConfigStub is the search configuration published into a project.
//
// The Postgres engine is deliberately absent from it: it takes the
// application's own pool, which no configuration string can name, and the
// provider fetches it from the container. So there is nothing to configure
// for the default engine, which is the point — an application searching its
// own tsvector columns needs no infrastructure and no configuration beyond
// the engine name.
const ConfigStub = `package configs

import "lemmego.org/config"

// Search is the search configuration. Add it to All in configs.go, under
// the key the provider reads:
//
//	"search": Search(),
func Search() config.M {
	return config.M{
		// postgres searches the tsvector columns this application already
		// has, and needs nothing else running. meilisearch and typesense keep
		// their own indexes and have to be reachable at boot — a configured engine that
		// cannot be reached fails the boot rather than answering nothing.
		"engine": config.MustEnv("SEARCH_ENGINE", "postgres"),

		// Namespaces every index name, and bounds what a flush can empty.
		// Set it per environment: without one, ` + "`lemmego run search:flush posts`" + `
		// from a laptop empties production's posts index. Meaningless to the
		// postgres engine, which has no index of its own to name.
		"prefix": config.MustEnv("SEARCH_PREFIX", ""),

		"meilisearch": config.M{
			"host": config.MustEnv("SEARCH_MEILISEARCH_URL", "http://127.0.0.1:7700"),

			// A key scoped to the actions this application performs, not the
			// master key — that one can create and drop every index on the
			// instance, which is more authority than answering a search box
			// needs.
			"key": config.MustEnv("SEARCH_MEILISEARCH_KEY", ""),
		},
		"typesense": config.M{
			"host": config.MustEnv("SEARCH_TYPESENSE_URL", "http://127.0.0.1:8108"),

			// Read and write access use separate scoped keys. Leave write_key
			// empty on application processes that only perform searches.
			"search_key": config.MustEnv("SEARCH_TYPESENSE_SEARCH_KEY", ""),
			"write_key":  config.MustEnv("SEARCH_TYPESENSE_WRITE_KEY", ""),
		},
	}
}
`
