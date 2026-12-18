package apptest

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/orm"
)

// Configuration belongs to an application, so two applications built in one
// process — two tests in one package, which is every suite — each see their
// own, through every way there is to read it. There used to be one
// process-wide map that every application was filled from and most packages
// read, which is what kept a suite's tests from running side by side.

func isolationConfig(name string) config.M {
	return config.M{
		"app":     config.M{"name": name, "env": "test", "port": 0},
		"session": config.M{"lifetime": 30},
	}
}

// whoAmI answers with what the request can see of its application's
// configuration, through the Context and through the request's context.
func whoAmI(a app.App) {
	a.Router().Get("/whoami", func(c app.Context) error {
		fromContext, ok := config.FromContext(c.RequestContext())
		owner, owned := app.FromContext(c.RequestContext())
		return c.JSON(app.M{
			"config":       c.Config().String("app.name"),
			"context":      fromContext.String("app.name"),
			"context_ok":   ok,
			"same_app":     owned && owner == c.App(),
			"hook_through": probeName(c.RequestContext(), probeDB(c)),
		})
	})
}

// probeDB is the probe's ORM, stored on the request by the test's middleware.
func probeDB(c app.Context) *orm.DB {
	db, _ := c.Get("probe_db").(*orm.DB)
	return db
}

// IsolationProbe is a model whose BeforeCreate hook records the application
// name its context carries, the way a project's model reads a setting such as
// app.test_mode.
type IsolationProbe struct {
	ID      int `orm:"primaryKey;autoIncrement"`
	Label   string
	Created string `orm:"-"`
}

func (p *IsolationProbe) BeforeCreate(ctx context.Context) error {
	cfg, _ := config.FromContext(ctx)
	p.Created = cfg.String("app.name", "no configuration")
	return nil
}

// probeName creates a row through the ORM with ctx and reports what the hook
// saw. An empty string means there was no database to create it in.
func probeName(ctx context.Context, db *orm.DB) string {
	if db == nil {
		return ""
	}
	probe := &IsolationProbe{Label: "probe"}
	if _, err := db.Model[IsolationProbe]().Create(ctx, probe); err != nil {
		return "error: " + err.Error()
	}
	return probe.Created
}

func openProbeDB(t *testing.T) *orm.DB {
	t.Helper()
	sqlDB, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "probe.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	if _, err := sqlDB.Exec(`CREATE TABLE isolation_probes (id INTEGER PRIMARY KEY AUTOINCREMENT, label TEXT)`); err != nil {
		t.Fatal(err)
	}
	return orm.Open(sqlDB, orm.SQLite())
}

func bootIsolated(t *testing.T, name string, db *orm.DB) *App {
	t.Helper()
	return New(t,
		WithConfig(isolationConfig(name)),
		WithRoutes(whoAmI),
		WithMiddlewares(func(c app.Context) error {
			c.Set("probe_db", db)
			return c.Next()
		}),
		WithoutChdir(),
	)
}

func TestTwoAppsInOneProcessEachSeeTheirOwnConfiguration(t *testing.T) {
	db := openProbeDB(t)
	first := bootIsolated(t, "first", db)
	second := bootIsolated(t, "second", db)

	for _, tc := range []struct {
		name string
		a    *App
	}{{"first", first}, {"second", second}} {
		// The application's own configuration.
		if got := tc.a.App().Config().String("app.name"); got != tc.name {
			t.Errorf("%s: a.App().Config() says app.name = %q", tc.name, got)
		}

		// A request handled by it: c.Config(), the request's context, and a
		// model hook run by a query made with the request's context.
		tc.a.Get("/whoami").Send().
			AssertStatus(200).
			AssertJSONPath("config", tc.name).
			AssertJSONPath("context", tc.name).
			AssertJSONPath("context_ok", true).
			AssertJSONPath("same_app", true).
			AssertJSONPath("hook_through", tc.name)

		// The test's own context, as a fixture seeded with a.Ctx() would use.
		cfg, ok := config.FromContext(tc.a.Ctx())
		if !ok || cfg.String("app.name") != tc.name {
			t.Errorf("%s: config.FromContext(a.Ctx()) = %q, %v", tc.name, cfg.String("app.name"), ok)
		}
		if owner, ok := app.FromContext(tc.a.Ctx()); !ok || owner != tc.a.App() {
			t.Errorf("%s: app.FromContext(a.Ctx()) did not find this App's application", tc.name)
		}
		if got := probeName(tc.a.Ctx(), db); got != tc.name {
			t.Errorf("%s: a model hook run with a.Ctx() saw app.name = %q", tc.name, got)
		}
	}
}

// The same, side by side. Run under -race this is also the proof that
// nothing the two applications read is shared and written.
func TestAppsWithDifferentConfigurationsRunInParallel(t *testing.T) {
	for _, name := range []string{"left", "right", "middle"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := bootIsolated(t, name, nil)
			for range 5 {
				a.Get("/whoami").Send().
					AssertStatus(200).
					AssertJSONPath("config", name).
					AssertJSONPath("context", name)
			}
		})
	}
}

// The map handed to WithConfig is the caller's and is never written to: the
// App rewrites its own copy. A suite that builds configs.All() once and
// passes it to every test must not see one test's rewrite in the next.
func TestWithConfigLeavesTheCallersMapAlone(t *testing.T) {
	shared := config.M{
		"app":   config.M{"name": "shared"},
		"cache": config.M{"driver": "memory", "prefix": "original:"},
	}

	a := New(t, WithConfig(shared), WithoutChdir())

	if got := shared["cache"].(config.M)["prefix"]; got != "original:" {
		t.Errorf("the caller's cache.prefix was rewritten to %v", got)
	}
	if got := a.App().Config().String("cache.prefix"); got == "original:" || got == "" {
		t.Errorf("the App's own cache.prefix = %q, want an isolated prefix", got)
	}
}
