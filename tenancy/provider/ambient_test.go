package provider

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"lemmego.org/app"
	"lemmego.org/orm"
	"lemmego.org/tenancy"
)

type scopedNote struct {
	tenancy.Scoped
	ID   int64 `db:"id" orm:"primaryKey;autoIncrement"`
	Body string
}

func (scopedNote) TableName() string { return "scoped_notes" }

// Inside Scoped the tenant transaction is the context's ambient one: an
// orm.Model query of a tenant-scoped model made with c runs in it and is
// stamped with the tenant, and once Scoped returns c carries what it did
// before.
func TestScopedMakesTheTenantTransactionAmbient(t *testing.T) {
	sqlDB, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "scoped.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	if _, err := sqlDB.Exec(`CREATE TABLE scoped_notes (id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id TEXT NOT NULL, body TEXT)`); err != nil {
		t.Fatal(err)
	}
	db := orm.Open(sqlDB, orm.SQLite())

	p := lifecycleProvider()
	p.DB = db
	p.Principal = func(app.Context) (tenancy.Principal, bool) { return member("ada"), true }

	var inside, after bool
	engine := app.Configure(
		app.WithEnv(map[string]string{"APP_NAME": "scoped", "APP_ENV": "test"}),
		app.WithRoutes([]app.RouteCallback{func(a app.App) {
			a.Router().Post("/notes", func(c app.Context) error {
				tx, _ := Tx(c)
				ambient, ok := orm.TxFrom(c)
				inside = ok && ambient == tx
				if _, err := orm.Model[scopedNote]().Create(c, &scopedNote{Body: "hello"}); err != nil {
					return err
				}
				return c.Text([]byte("ok"))
			}).UseBefore(func(c app.Context) error {
				orm.UseConnection(c, db)
				err := c.Next()
				_, stillInTx := orm.TxFrom(c)
				after = !stillInTx
				return err
			}, p.Scoped)
		}}))
	engine.WithHTTPMiddlewares([]app.HTTPMiddleware{p.resolve()})
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })

	r := httptest.NewRequest(http.MethodPost, "/notes", nil)
	r.Host = "acme.example.localhost"
	w := httptest.NewRecorder()
	engine.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /notes = %d %s", w.Code, w.Body)
	}
	if !inside {
		t.Error("inside Scoped the context's transaction was not the tenant transaction")
	}
	if !after {
		t.Error("after Scoped returned the context still carried its transaction")
	}
	var tenant string
	if err := sqlDB.QueryRow(`SELECT tenant_id FROM scoped_notes`).Scan(&tenant); err != nil || tenant != acmeID {
		t.Fatalf("the note's tenant = %q, %v, want %s", tenant, err, acmeID)
	}
}
