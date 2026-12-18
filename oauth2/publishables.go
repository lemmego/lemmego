package oauth2

import (
	"path/filepath"

	"lemmego.org/app"
	"lemmego.org/utils"
)

// Publish tags, namespaced by the module.
//
// `lemmego publish --tags` selects on these, and the selection is real — so a
// bare "migrations" would sweep in every other package that ever publishes
// one, and "config" already means something to queue and cache. Prefixing
// makes `--tags=oauth2-migrations` say what it does, which is the convention
// Passport uses too.
const (
	TagConfig     = "oauth2-config"
	TagMigrations = "oauth2-migrations"
)

// AddPublishables offers this package's configuration and migration to the
// project, so `lemmego publish` is the one familiar way to get them.
//
// The migration is published rather than run at boot because the schema is
// something the application owns: published, it can be read, edited, rolled
// back alongside every other migration, and found in schema_migrations where
// an operator expects it. Creating the tables silently at startup would put
// five tables in someone's database that nothing in their project mentions.
//
// Paths come from the project's configured directories rather than the
// conventional ones, so a project that moved its migrations gets its files
// where it asked for them. queue and cache both hardcode these and would
// write to the wrong place in such a project.
func (p *Provider) AddPublishables() []*app.Publishable {
	p.mu.RLock()
	cfg := p.appConfig
	p.mu.RUnlock()
	return []*app.Publishable{
		{
			FilePath: filepath.Join(utils.ConfigPath(cfg), "oauth.go"),
			Content:  []byte(ConfigStub),
			Tag:      TagConfig,
		},
		{
			FilePath: filepath.Join(utils.MigrationPath(cfg),
				MigrationVersion+"_create_oauth2_tables.go"),
			Content: []byte(MigrationStub),
			Tag:     TagMigrations,
		},
	}
}
