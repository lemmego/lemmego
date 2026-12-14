package search

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Engine names the built-in engines, so a configuration string is not a
// literal at every call site.
const (
	EnginePostgres  = "postgres"
	EngineMeili     = "meilisearch"
	EngineTypesense = "typesense"
)

// Config is how an engine is selected and configured.
//
// Per-engine blocks are inline rather than in the engine packages, so that an
// engine subpackage needs no config type of its own and this package needs no
// import of it — cache's shape, for cache's reason.
type Config struct {
	// Engine selects the backend. Empty defaults to postgres, because that is
	// the engine that needs no infrastructure an application does not already
	// have.
	Engine string

	// Prefix namespaces every index name an engine writes or reads.
	//
	// It is also what bounds Flush, which is the reason an engine sharing an
	// instance between environments insists on one: without it, a
	// `search:flush posts` run from a laptop empties production's posts
	// index. Meaningless to the postgres engine, which has no index of its
	// own to name.
	Prefix string

	Postgres  PostgresConfig
	Meili     MeiliConfig
	Typesense TypesenseConfig
}

// PostgresConfig carries the handle, not a DSN.
//
// The engine searches the application's own tables, so it must use the
// application's own pool — one pool, one set of limits — rather than opening a
// second one whose size nobody configured.
type PostgresConfig struct {
	DB Querier
}

// MeiliConfig configures the Meilisearch engine.
type MeiliConfig struct {
	// Host is the base URL, such as http://127.0.0.1:7700.
	Host string

	// APIKey should be a key scoped to the actions this application performs,
	// not the master key. The master key can create and drop every index on
	// the instance, which is more authority than a web process needs to
	// answer a search box.
	APIKey string

	// Timeout bounds every request. Zero means a sensible default, which is
	// not http.Client's own: that one has no timeout at all, so a hung
	// instance would hold a request goroutine until the client gave up,
	// which it never would.
	Timeout time.Duration
}

// TypesenseConfig configures the Typesense engine.
type TypesenseConfig struct {
	// Host is the base URL, such as http://127.0.0.1:8108. A path prefix is
	// allowed for a reverse proxy; query strings and credentials are not.
	Host string

	// SearchAPIKey is scoped to searching collections. Keep it separate from
	// WriteAPIKey so a web request cannot use an indexing credential.
	SearchAPIKey string

	// WriteAPIKey is scoped to document import, deletion and truncation. It is
	// optional for a search-only deployment.
	WriteAPIKey string

	// Timeout bounds search and indexing HTTP requests. Zero selects the
	// engine's default.
	Timeout time.Duration

	// Collections are Typesense collection schemas, keyed by the unprefixed
	// collection name: the body of a POST /collections without its "name",
	// which the engine sets with the prefix. Typesense refuses a write to a
	// collection that does not exist, so a write that finds one missing
	// creates it from here and is retried once. A collection with no schema
	// here must be created some other way before anything is written to it.
	Collections map[string]json.RawMessage
}

func (c *Config) normalizeAndValidate() error {
	c.Engine = strings.TrimSpace(c.Engine)
	if c.Engine == "" {
		c.Engine = EnginePostgres
	}
	c.Prefix = strings.TrimSpace(c.Prefix)

	if c.Prefix != "" {
		if err := ValidKey(c.Prefix); err != nil {
			return fmt.Errorf("search: the index prefix %q is not usable as part "+
				"of an index name: %w", c.Prefix, err)
		}
	}
	return nil
}
