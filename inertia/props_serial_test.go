package inertia

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"

	"lemmego.org/app"
	"lemmego.org/orm"
)

type serialNote struct {
	ID   int64 `orm:"primaryKey;autoIncrement"`
	Body string
}

func (serialNote) TableName() string { return "serial_notes" }

// inFlight counts the props resolving at once, and the most there were.
type inFlight struct {
	now, most atomic.Int32
}

func (f *inFlight) enter() {
	n := f.now.Add(1)
	for {
		most := f.most.Load()
		if n <= most || f.most.CompareAndSwap(most, n) {
			return
		}
	}
}

func (f *inFlight) leave() { f.now.Add(-1) }

// serialApp serves /report: a page whose props — its own, a deferred one, one
// middleware set and a shared one — each query the database with c, inside a
// transaction the route switches c to (X-Tx: 1) or not.
type serialApp struct {
	handler http.Handler
	version string
	flight  *inFlight
	// barrier, when set, holds each prop until all of them have started
	// or a second has passed.
	barrier atomic.Pointer[sync.WaitGroup]
}

const serialProps = 6 // the page's own four, the middleware's and the shared one

func bootSerialProps(t *testing.T) *serialApp {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join(dir, "public", "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "public", "build", "manifest.json"), []byte(`{"v":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root.html")
	if err := os.WriteFile(root, []byte("<!doctype html><html><head>{{ .inertiaHead }}</head><body>{{ .inertia }}</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	pool, err := sql.Open("sqlite", filepath.Join(dir, "serial.db"))
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	if _, err := pool.Exec(`CREATE TABLE serial_notes (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	db := orm.Open(pool, orm.SQLite())

	sa := &serialApp{flight: &inFlight{}}
	prop := func(c app.Context, write bool) func(context.Context) (any, error) {
		return func(context.Context) (any, error) {
			sa.flight.enter()
			defer sa.flight.leave()
			if barrier := sa.barrier.Load(); barrier != nil {
				barrier.Done()
				waited := make(chan struct{})
				go func() { barrier.Wait(); close(waited) }()
				select {
				case <-waited:
				case <-time.After(time.Second):
				}
			}
			if _, inTx := orm.TxFrom(c); inTx && write {
				// A savepoint of the request's transaction.
				if err := orm.Transaction(c, func(ctx context.Context) error {
					_, err := orm.Model[serialNote]().Create(ctx, &serialNote{Body: "from a prop"})
					return err
				}); err != nil {
					return nil, err
				}
			}
			n, err := orm.Model[serialNote]().Count(c)
			time.Sleep(2 * time.Millisecond) // widens the window a second prop would overlap in
			return n, err
		}
	}

	provider := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) { cfg.RootTemplate = root }}
	vars := map[string]string{"APP_NAME": "serial", "APP_ENV": "test", EnvDevTools: "false", EnvSSR: "false", EnvSSRURL: ""}
	a := app.Configure(app.WithEnv(vars),
		app.WithProviders([]app.Provider{provider}),
		app.WithRoutes([]app.RouteCallback{func(a app.App) {
			a.Router().Get("/report", func(c app.Context) error {
				Get(c.App()).ShareProp("shared", prop(c, false))
				r := c.Request()
				c.SetRequest(r.WithContext(SetProps(r.Context(), map[string]any{"middleware": prop(c, false)})))
				page := func() error {
					return Respond(c, "Report", map[string]any{
						"a":        prop(c, false),
						"b":        prop(c, true),
						"c":        Always(prop(c, false)),
						"d":        Merge(prop(c, false)),
						"deferred": Defer(prop(c, false)),
					})
				}
				if r.Header.Get("X-Tx") == "" {
					defer orm.UseConnection(c, db)()
					return page()
				}
				return db.Transaction(c, func(tx *orm.Tx) error {
					defer orm.UseTx(c, tx)()
					return page()
				})
			})
		}}))
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	in, ok := app.Lookup[*Inertia](a)
	if !ok {
		t.Fatal("no Inertia instance was registered")
	}
	sa.handler, sa.version = a.Handler(), in.Version()
	return sa
}

func (sa *serialApp) get(t *testing.T, header http.Header) (*httptest.ResponseRecorder, int32) {
	t.Helper()
	sa.flight.most.Store(0)
	r := httptest.NewRequest(http.MethodGet, "/report", nil)
	for k, v := range header {
		r.Header[k] = v
	}
	w := httptest.NewRecorder()
	sa.handler.ServeHTTP(w, r)
	return w, sa.flight.most.Load()
}

// TestPropsTakeTurnsInsideATransaction: a page rendered inside a transaction
// (orm.UseTx) resolves its lazy props one at a time — the page's own, a
// deferred one on its partial reload, the one middleware set and the shared
// one — so they query the transaction's one connection in turn, a prop's
// savepoint included, and the page renders; without a transaction they
// still resolve at once. Run under -race.
func TestPropsTakeTurnsInsideATransaction(t *testing.T) {
	sa := bootSerialProps(t)
	inTx := inertiaHeader(sa.version)
	inTx.Set("X-Tx", "1")

	w, most := sa.get(t, inTx)
	if w.Code != http.StatusOK {
		t.Fatalf("in a transaction: %d %s", w.Code, w.Body)
	}
	if most != 1 {
		t.Errorf("in a transaction %d props resolved at once, want 1", most)
	}
	props := AssertFromString(t, w.Body.String()).Props()
	for _, key := range []string{"a", "b", "c", "d", "middleware", "shared"} {
		if _, ok := props[key]; !ok {
			t.Errorf("%s missing: %v", key, props)
		}
	}

	partial := inertiaHeader(sa.version, "X-Inertia-Partial-Component", "Report", "X-Inertia-Partial-Data", "deferred,a,b")
	partial.Set("X-Tx", "1")
	w, most = sa.get(t, partial)
	if w.Code != http.StatusOK {
		t.Fatalf("a partial reload in a transaction: %d %s", w.Code, w.Body)
	}
	if most != 1 {
		t.Errorf("a partial reload in a transaction resolved %d props at once, want 1", most)
	}
	if got := AssertFromString(t, w.Body.String()).Props(); got["deferred"] == nil || got["b"] == nil {
		t.Errorf("the reload's props: %v", got)
	}

	// No transaction: every prop starts before any finishes.
	barrier := &sync.WaitGroup{}
	barrier.Add(serialProps)
	sa.barrier.Store(barrier)
	defer sa.barrier.Store(nil)
	w, most = sa.get(t, inertiaHeader(sa.version))
	if w.Code != http.StatusOK {
		t.Fatalf("with no transaction: %d %s", w.Code, w.Body)
	}
	if most != serialProps {
		t.Errorf("with no transaction %d of %d props resolved at once, want all", most, serialProps)
	}
}
