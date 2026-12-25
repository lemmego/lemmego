package ormconnector

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/db/dbconfig"
	"lemmego.org/factory"
	"lemmego.org/fake"
	"lemmego.org/orm"
)

// The ambient connection and transaction (orm.Model, orm.Transaction, the
// switching functions) on every database: SQLite always, Postgres, MySQL
// and MariaDB when their DSN is set (see integration_test.go).

type AmbientItem struct {
	ID        int64 `orm:"primaryKey;autoIncrement"`
	Name      string
	CreatedAt int64
}

func (AmbientItem) TableName() string { return "ambient_items" }

type ambientBackend struct {
	name   string // the DB_DRIVER
	family string
	envVar string // empty for SQLite
}

var ambientBackends = []ambientBackend{
	{name: "sqlite", family: "sqlite"},
	{name: "postgres", family: "postgres", envVar: "ORM_POSTGRES_DSN"},
	{name: "mysql", family: "mysql", envVar: "ORM_MYSQL_DSN"},
	{name: "mariadb", family: "mysql", envVar: "ORM_MARIADB_DSN"},
}

var ambientDDL = map[string][]string{
	"sqlite": {`DROP TABLE IF EXISTS ambient_items`,
		`CREATE TABLE ambient_items (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, created_at INTEGER)`},
	"postgres": {`DROP TABLE IF EXISTS ambient_items`,
		`CREATE TABLE ambient_items (id SERIAL PRIMARY KEY, name TEXT NOT NULL UNIQUE, created_at BIGINT)`},
	"mysql": {`DROP TABLE IF EXISTS ambient_items`,
		`CREATE TABLE ambient_items (id INT AUTO_INCREMENT PRIMARY KEY, name VARCHAR(100) NOT NULL UNIQUE, created_at BIGINT) ENGINE=InnoDB`},
}

// settings are the backend's connection settings and the environment that
// selects them.
func (b ambientBackend) settings(t *testing.T) (dbconfig.Connection, map[string]string) {
	t.Helper()
	if b.envVar == "" {
		path := filepath.Join(t.TempDir(), "ambient.sqlite")
		return dbconfig.Connection{Driver: "sqlite", Database: path},
			map[string]string{"DB_CONNECTION": "sqlite", "DB_DRIVER": "sqlite", "DB_DATABASE": path}
	}
	dsn := os.Getenv(b.envVar)
	if dsn == "" {
		t.Skipf("set %s to run the %s integration tests", b.envVar, b.name)
	}
	return dbconfig.Connection{Driver: b.name, URL: dsn, MaxOpenConns: 4}, map[string]string{"DB_DRIVER": b.name, "DB_URL": dsn}
}

// statementLog records the statements a connection runs.
type statementLog struct {
	mu         sync.Mutex
	statements []string
}

func (l *statementLog) logger(_ context.Context, event orm.QueryEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.statements = append(l.statements, event.SQL)
}

func (l *statementLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	taken := l.statements
	l.statements = nil
	return taken
}

// names joins the items' names, failing the test on err: names(t)(q.All(ctx)).
func names(t *testing.T) func([]AmbientItem, error) string {
	t.Helper()
	return func(items []AmbientItem, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, item := range items {
			out = append(out, item.Name)
		}
		return strings.Join(out, ",")
	}
}

func TestIntegrationAmbientConnection(t *testing.T) {
	for _, b := range ambientBackends {
		t.Run(b.name, func(t *testing.T) {
			settings, env := b.settings(t)
			engine := app.Configure(app.WithEnv(env), app.WithRoutes([]app.RouteCallback{func(a app.App) {
				a.Router().Post("/items/{name}", func(c app.Context) error {
					item := &AmbientItem{Name: c.Param("name"), CreatedAt: time.Now().UnixNano()}
					if _, err := orm.Model[AmbientItem]().Create(c, item); err != nil {
						return err
					}
					return c.Text([]byte(fmt.Sprint(item.ID)))
				})
				a.Router().Get("/items/{id}", func(c app.Context) error {
					item, err := orm.FromRoute[AmbientItem](c, "id")
					if err != nil {
						return err
					}
					return c.Text([]byte(item.Name))
				})
			}}))
			provider := &Provider{}
			engine.WithProviders([]app.Provider{provider})
			if err := engine.Boot(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
			db := provider.DB()
			for _, statement := range ambientDDL[b.family] {
				if _, err := db.Exec(context.Background(), statement); err != nil {
					t.Fatalf("%v\nSQL: %s", err, statement)
				}
			}
			handler := engine.Handler()
			serve := func(method, path string) (int, string) {
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, httptest.NewRequest(method, path, nil))
				return w.Code, w.Body.String()
			}
			// Every context the application hands out carries the default.
			appCtx := app.ContextWithApp(context.Background(), engine)
			q := orm.Model[AmbientItem]()
			reset := func(t *testing.T) {
				t.Helper()
				if _, err := orm.Exec(appCtx, "DELETE FROM ambient_items"); err != nil {
					t.Fatal(err)
				}
			}

			t.Run("RequestUsesTheDefaultConnection", func(t *testing.T) {
				reset(t)
				code, id := serve(http.MethodPost, "/items/from-request")
				if code != http.StatusOK {
					t.Fatalf("POST = %d %s", code, id)
				}
				if code, body := serve(http.MethodGet, "/items/"+id); code != http.StatusOK || body != "from-request" {
					t.Fatalf("GET = %d %q", code, body)
				}
				if code, _ := serve(http.MethodGet, "/items/999999"); code != http.StatusNotFound {
					t.Fatalf("GET a missing item = %d, want 404", code)
				}
				if code, _ := serve(http.MethodGet, "/items/not-a-number"); code != http.StatusNotFound {
					t.Fatalf("GET a malformed id = %d, want 404", code)
				}
				if got := names(t)(db.Model[AmbientItem]().All(context.Background())); got != "from-request" {
					t.Fatalf("the request wrote elsewhere: %q", got)
				}
				if n, err := q.Count(appCtx); err != nil || n != 1 {
					t.Fatalf("an application context's Count = %d, %v", n, err)
				}
				if _, err := q.Count(context.Background()); !errors.Is(err, orm.ErrNoConnection) {
					t.Fatalf("a bare context's Count = %v, want ErrNoConnection", err)
				}
			})

			t.Run("TransactionCommitsRollsBackAndPanics", func(t *testing.T) {
				reset(t)
				if err := orm.Transaction(appCtx, func(ctx context.Context) error {
					_, err := q.Create(ctx, &AmbientItem{Name: "kept"})
					return err
				}); err != nil {
					t.Fatal(err)
				}
				_ = orm.Transaction(appCtx, func(ctx context.Context) error {
					_, _ = q.Create(ctx, &AmbientItem{Name: "rolled-back"})
					return errors.New("no")
				})
				func() {
					defer func() { _ = recover() }()
					_ = orm.Transaction(appCtx, func(ctx context.Context) error {
						_, _ = q.Create(ctx, &AmbientItem{Name: "panicked"})
						panic("boom")
					})
				}()
				if got := names(t)(q.All(appCtx)); got != "kept" {
					t.Fatalf("rows = %q", got)
				}
			})

			// A nested transaction that fails on a constraint rolls back to
			// its savepoint; the outer transaction carries on and commits —
			// on Postgres, which aborts a transaction at its first error, only
			// a savepoint makes that possible.
			t.Run("NestedTransactionIsASavepoint", func(t *testing.T) {
				reset(t)
				err := orm.Transaction(appCtx, func(ctx context.Context) error {
					if _, err := q.Create(ctx, &AmbientItem{Name: "outer"}); err != nil {
						return err
					}
					inner := orm.Transaction(ctx, func(ctx context.Context) error {
						if _, err := q.Create(ctx, &AmbientItem{Name: "inner"}); err != nil {
							return err
						}
						_, err := q.Create(ctx, &AmbientItem{Name: "outer"}) // duplicate
						return err
					})
					if !errors.Is(inner, orm.ErrConstraint) {
						return fmt.Errorf("the inner transaction = %v, want a constraint error", inner)
					}
					if err := orm.Transaction(ctx, func(ctx context.Context) error {
						_, err := q.Create(ctx, &AmbientItem{Name: "after"})
						return err
					}); err != nil {
						return err
					}
					_, err := q.Create(ctx, &AmbientItem{Name: "last"})
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
				if got := names(t)(q.Oldest("id").All(appCtx)); got != "outer,after,last" {
					t.Fatalf("rows = %q", got)
				}
			})

			// orm.Transaction called with a request's c switches c to the
			// transaction while fn runs: a query made with the c fn captured
			// joins it, and c carries what it did before once the
			// transaction has committed, rolled back or panicked. A nested
			// transaction leaves c on the outer one.
			t.Run("CapturedRequestContextJoinsTheTransaction", func(t *testing.T) {
				reset(t)
				c := app.NewContext(engine, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
				outside := func(t *testing.T) {
					t.Helper()
					if tx, ok := orm.TxFrom(c); ok {
						t.Fatalf("c still carries the finished transaction %p", tx)
					}
					if _, ok := orm.TxFrom(c.RequestContext()); ok {
						t.Fatal("c's request context still carries the finished transaction")
					}
				}

				// Rolled back by an error: the row written with c goes with it.
				err := orm.Transaction(c, func(ctx context.Context) error {
					tx, _ := orm.TxFrom(ctx)
					if got, ok := orm.TxFrom(c); !ok || got != tx {
						return fmt.Errorf("c carries %p, want the transaction %p", got, tx)
					}
					if got, ok := orm.TxFrom(c.RequestContext()); !ok || got != tx {
						return fmt.Errorf("c's request context carries %p, want the transaction %p", got, tx)
					}
					if _, err := q.Create(c, &AmbientItem{Name: "captured-rolled-back"}); err != nil {
						return err
					}
					return errors.New("roll back")
				})
				if err == nil || err.Error() != "roll back" {
					t.Fatalf("Transaction = %v", err)
				}
				outside(t)
				if got := names(t)(q.All(c)); got != "" {
					t.Fatalf("a row written with the captured c outlived the rollback: %q", got)
				}

				// Committed: the row written with c is kept, and c is back.
				if err := orm.Transaction(c, func(context.Context) error {
					_, err := q.Create(c, &AmbientItem{Name: "captured-kept"})
					return err
				}); err != nil {
					t.Fatal(err)
				}
				outside(t)

				// A panic rolls back and restores c before it carries on.
				func() {
					defer func() {
						if recover() == nil {
							t.Fatal("the panic did not carry on")
						}
					}()
					_ = orm.Transaction(c, func(context.Context) error {
						_, _ = q.Create(c, &AmbientItem{Name: "captured-panicked"})
						panic("boom")
					})
				}()
				outside(t)

				// Nested: the inner transaction is a savepoint of the outer
				// one, and c is on the outer transaction after it.
				err = orm.Transaction(c, func(ctx context.Context) error {
					outer, _ := orm.TxFrom(ctx)
					inner := orm.Transaction(c, func(context.Context) error {
						if _, err := q.Create(c, &AmbientItem{Name: "captured-inner"}); err != nil {
							return err
						}
						return errors.New("undo the inner")
					})
					if inner == nil {
						return errors.New("the inner transaction did not fail")
					}
					if got, ok := orm.TxFrom(c); !ok || got != outer {
						return fmt.Errorf("after the inner transaction c carries %p, want the outer %p", got, outer)
					}
					_, err := q.Create(c, &AmbientItem{Name: "captured-outer"})
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
				outside(t)
				if got := names(t)(q.Oldest("id").All(c)); got != "captured-kept,captured-outer" {
					t.Fatalf("rows = %q", got)
				}
			})

			// The connector registers a factory.Persister that saves with
			// orm.Create: on the connection, and in a transaction the
			// context carries, rolled back with it.
			t.Run("FactoryPersisterSavesWithOrmCreate", func(t *testing.T) {
				reset(t)
				items := factory.New(func(f *fake.Faker) AmbientItem { return AmbientItem{Name: f.Unique().Word()} })
				faker := fake.New(1)
				if _, ok := factory.PersisterFrom(appCtx); !ok {
					t.Fatal("no factory.Persister registered")
				}
				created, err := factory.Create(appCtx, faker, items)
				if err != nil || created.ID == 0 {
					t.Fatalf("Create = %+v, %v", created, err)
				}
				_ = orm.Transaction(appCtx, func(ctx context.Context) error {
					if _, err := factory.Create(ctx, faker, items); err != nil {
						t.Error(err)
					}
					return errors.New("roll back")
				})
				if got := names(t)(q.All(appCtx)); got != created.Name {
					t.Fatalf("rows = %q, want only %q", got, created.Name)
				}
				// A context with no connection falls back to the provider's.
				bare := factory.WithPersister(context.Background(), FactoryPersister{DB: db})
				if _, err := factory.Create(bare, faker, items); err != nil {
					t.Fatal(err)
				}
			})

			// Reads go to the replica, writes and locking reads to the
			// primary, and everything in a transaction to the transaction.
			t.Run("ReplicaTakesReadsOnly", func(t *testing.T) {
				reset(t)
				var replicaLog statementLog
				replica, err := Connect(settings, orm.WithLogger(replicaLog.logger))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { replica.Close() })
				ctx := orm.WithReplica(appCtx, replica)

				if _, err := q.Create(ctx, &AmbientItem{Name: "written"}); err != nil {
					t.Fatal(err)
				}
				if _, err := q.Where(orm.Eq("name", "written")).UpdateAll(ctx, map[string]any{"created_at": 1}); err != nil {
					t.Fatal(err)
				}
				if got := replicaLog.take(); len(got) != 0 {
					t.Fatalf("writes ran on the replica: %v", got)
				}
				if got := names(t)(q.All(ctx)); got != "written" {
					t.Fatalf("All = %q", got)
				}
				if _, err := q.Count(ctx); err != nil {
					t.Fatal(err)
				}
				if got := replicaLog.take(); len(got) != 2 {
					t.Fatalf("the replica ran %v, want the two reads", got)
				}
				err = orm.Transaction(ctx, func(ctx context.Context) error {
					if _, err := q.All(ctx); err != nil {
						return err
					}
					if b.family == "sqlite" {
						return nil
					}
					_, err := q.Where(orm.Eq("name", "written")).ForUpdate().All(ctx)
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
				if got := replicaLog.take(); len(got) != 0 {
					t.Fatalf("a transaction's reads ran on the replica: %v", got)
				}
				if b.family != "sqlite" {
					if _, err := q.ForUpdate().All(ctx); !errors.Is(err, orm.ErrLockOutsideTransaction) {
						t.Fatalf("a locking read outside a transaction = %v", err)
					}
					if got := replicaLog.take(); len(got) != 0 {
						t.Fatalf("a locking read went to the replica: %v", got)
					}
				}
			})

			// A whole request, a block and one query.
			t.Run("SwitchingAtEachLevel", func(t *testing.T) {
				reset(t)
				var otherLog statementLog
				other, err := Connect(settings, orm.WithLogger(otherLog.logger))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { other.Close() })

				c := app.NewContext(engine, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
				if _, err := q.Count(c); err != nil || len(otherLog.take()) != 0 {
					t.Fatalf("the request's default: %v", err)
				}
				restore := orm.UseConnection(c, other)
				if _, err := q.Count(c); err != nil || len(otherLog.take()) != 1 {
					t.Fatalf("after UseConnection the query did not run on it: %v", err)
				}
				if _, err := q.On(db).Count(c); err != nil || len(otherLog.take()) != 0 {
					t.Fatalf("On did not override the request's connection: %v", err)
				}
				restore()
				if _, err := q.Count(orm.WithConnection(c, other)); err != nil || len(otherLog.take()) != 1 {
					t.Fatalf("WithConnection: %v", err)
				}
				if _, err := q.Count(c); err != nil || len(otherLog.take()) != 0 {
					t.Fatalf("restore did not put the default back: %v", err)
				}
			})

			// A statement budget inside an ambient transaction: on Postgres
			// statement_timeout set for the one statement, on MySQL the hint.
			t.Run("BudgetInsideATransaction", func(t *testing.T) {
				slow := map[string]orm.Predicate{
					"postgres": orm.RawPredicate("pg_sleep(3) IS NOT NULL"),
					"mysql":    orm.RawPredicate("(SELECT COUNT(*) FROM information_schema.columns a, information_schema.columns b, information_schema.columns c) > 0"),
				}[b.family]
				if b.name != "postgres" && b.name != "mysql" {
					t.Skip("the transaction-specific budget is Postgres's; MySQL's hint is the same in or out")
				}
				reset(t)
				// pg_sleep in WHERE runs once per row, so there must be one.
				if _, err := q.Create(appCtx, &AmbientItem{Name: "slow"}); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(appCtx, 10*time.Second)
				defer cancel()
				started := time.Now()
				err := orm.Transaction(ctx, func(ctx context.Context) error {
					_, err := q.Where(slow).MaxExecutionTime(200 * time.Millisecond).All(ctx)
					return err
				})
				if !errors.Is(err, orm.ErrStatementTimeout) {
					t.Fatalf("got %v, want ErrStatementTimeout", err)
				}
				if took := time.Since(started); took > 2*time.Second {
					t.Fatalf("a 200ms budget took %s", took)
				}
			})
		})
	}
}
