package ormconnector

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/app"
	"lemmego.org/db/dbconfig"
	"lemmego.org/orm"
)

// A request's *app.Ctx as the context the ORM's switching functions change:
// UseConnection and UseReplica set the connection in a field of the Ctx,
// which c, its request context and contexts derived from either answer.
// These live here rather than in the ORM's own tests so that the ORM's test
// binary, whose benchmarks gate its performance, does not link the
// framework.

type requestNote struct {
	ID   int64 `orm:"primaryKey;autoIncrement"`
	Body string
}

func (requestNote) TableName() string { return "request_notes" }

// openRequestDB is an in-memory SQLite database holding one note, body.
func openRequestDB(t testing.TB, body string) *orm.DB {
	t.Helper()
	db, err := Connect(dbconfig.Connection{Driver: "sqlite3", Database: ":memory:", MaxOpenConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	if _, err := db.Exec(ctx, `CREATE TABLE request_notes (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if body != "" {
		if _, err := db.Exec(ctx, `INSERT INTO request_notes (body) VALUES (?)`, body); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func newRequestCtx() *app.Ctx {
	return app.NewContext(nil, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}

func requestBodies(ctx context.Context) (string, error) {
	notes, err := orm.Model[requestNote]().Oldest("id").All(ctx)
	if err != nil {
		return "", err
	}
	out := ""
	for i, note := range notes {
		if i > 0 {
			out += ","
		}
		out += note.Body
	}
	return out, nil
}

func TestUseConnectionSwitchesARequestContext(t *testing.T) {
	main, other := openRequestDB(t, "main"), openRequestDB(t, "other")

	c := newRequestCtx()
	restoreMain := orm.UseConnection(c, main)
	if got, err := requestBodies(c); got != "main" {
		t.Fatalf("request = %q, %v", got, err)
	}
	restore := orm.UseConnection(c, other)
	for name, ctx := range map[string]context.Context{
		"c":              c,
		"RequestContext": c.RequestContext(),
		"derived":        context.WithValue(c, struct{}{}, 1),
	} {
		if got, err := requestBodies(ctx); got != "other" {
			t.Fatalf("%s after UseConnection = %q, %v", name, got, err)
		}
	}
	restore()
	if got, err := requestBodies(c); got != "main" {
		t.Fatalf("after restore = %q, %v", got, err)
	}
	restoreMain()
	if _, err := requestBodies(c); !errors.Is(err, orm.ErrNoConnection) {
		t.Fatalf("after the last restore = %v, want ErrNoConnection", err)
	}
}

func TestUseReplicaOnARequestContext(t *testing.T) {
	primary, replica := openRequestDB(t, "primary"), openRequestDB(t, "replica")

	c := newRequestCtx()
	orm.UseConnection(c, primary)
	orm.UseReplica(c, replica)
	if got, err := requestBodies(c); got != "replica" {
		t.Fatalf("a read with UseReplica = %q, %v; want the replica's", got, err)
	}
	if _, err := orm.Model[requestNote]().Create(c, &requestNote{Body: "written"}); err != nil {
		t.Fatal(err)
	}
	if got, err := requestBodies(orm.WithConnection(context.Background(), primary)); got != "primary,written" {
		t.Fatalf("the write went elsewhere: primary has %q, %v", got, err)
	}
}

// A Find with the connection in a request's *app.Ctx, which keeps it in a
// field, against the same Find on the explicit handle.
func BenchmarkReadFindAmbientCtx(b *testing.B) {
	db := openRequestDB(b, "")
	for i := 1; i <= 1000; i++ {
		if _, err := db.Exec(context.Background(), `INSERT INTO request_notes (body) VALUES (?)`, fmt.Sprintf("note %d", i)); err != nil {
			b.Fatal(err)
		}
	}
	c := newRequestCtx()
	orm.UseConnection(c, db)
	for _, run := range []struct {
		name  string
		query func() *orm.Query[requestNote]
	}{
		{"Ctx", func() *orm.Query[requestNote] { return orm.Model[requestNote]() }},
		{"Explicit", func() *orm.Query[requestNote] { return db.Model[requestNote]() }},
	} {
		b.Run(run.name, func(b *testing.B) {
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				i++
				if _, err := run.query().Find(c, int64(i%1000+1)); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
