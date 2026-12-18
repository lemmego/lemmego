package configs

// Kept in step with provider.ConfigStub in lemmego.org/search, so a
// project scaffolded by the CLI and one that ran
// `lemmego publish --tags=search-config` get the same file.

import "lemmego.org/config"

// Search is the configuration All puts under "search".
func Search() config.M {
	return config.M{
		// postgres searches the tsvector columns this application already
		// has, and needs nothing else running. meilisearch keeps its own
		// index and has to be reachable at boot — a configured engine that
		// cannot be reached fails the boot rather than answering nothing.
		"engine": config.MustEnv("SEARCH_ENGINE", "postgres"),

		// Namespaces every index name, and bounds what a flush can empty.
		// Set it per environment: without one,
		// `lemmego run search:flush notes` from a laptop empties
		// production's notes index. Meaningless to the postgres engine,
		// which has no index of its own to name.
		"prefix": config.MustEnv("SEARCH_PREFIX", ""),

		"meilisearch": config.M{
			"host": config.MustEnv("SEARCH_MEILISEARCH_URL", "http://127.0.0.1:7700"),

			// A key scoped to the actions this application performs, not the
			// master key — that one can create and drop every index on the
			// instance, which is more authority than answering a search box
			// needs.
			"key": config.MustEnv("SEARCH_MEILISEARCH_KEY", ""),
		},
	}
}
