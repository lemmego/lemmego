package orm_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"lemmego.org/ctxkey"
	"lemmego.org/orm"
)

// setterCtx keeps values set on it for every later lookup, as a request's
// *app.Ctx does, so UseConnection and its relatives can be tested without
// linking the framework into the ORM's tests: a test binary carrying the
// framework's packages pays a larger fixed cost in every garbage collection,
// which the read and write benchmarks here then measure as the ORM's. The
// *app.Ctx itself is tested with the ORM in lemmego.org/connectors/orm.
type setterCtx struct {
	context.Context
	mu     sync.Mutex
	values map[*ctxkey.Key]any
}

func newSetterCtx() *setterCtx {
	return &setterCtx{Context: context.Background(), values: map[*ctxkey.Key]any{}}
}

func (s *setterCtx) SetValue(key *ctxkey.Key, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if value == nil {
		delete(s.values, key)
		return
	}
	s.values[key] = value
}

func (s *setterCtx) Value(key any) any {
	if k, ok := key.(*ctxkey.Key); ok {
		s.mu.Lock()
		value, found := s.values[k]
		s.mu.Unlock()
		if found {
			return value
		}
	}
	return s.Context.Value(key)
}

type ambientNote struct {
	ID        int64 `orm:"primaryKey;autoIncrement"`
	Body      string
	AuthorID  int64
	CreatedAt int64
	Tags      []ambientTag `orm:"many2many:ambient_note_tags"`
}

func (ambientNote) TableName() string { return "ambient_notes" }

type ambientTag struct {
	ID   int64 `orm:"primaryKey;autoIncrement"`
	Name string
}

func (ambientTag) TableName() string { return "ambient_tags" }

type ambientAuthor struct {
	ID   int64 `orm:"primaryKey;autoIncrement"`
	Name string
}

func (ambientAuthor) TableName() string { return "ambient_authors" }

type ambientCode struct {
	Code string `orm:"primaryKey"`
	Name string
}

func (ambientCode) TableName() string { return "ambient_codes" }

const ambientSchema = `
CREATE TABLE ambient_notes (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT, author_id INTEGER, created_at INTEGER);
CREATE TABLE ambient_tags (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT);
CREATE TABLE ambient_note_tags (ambient_note_id INTEGER, ambient_tag_id INTEGER);
CREATE TABLE ambient_authors (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT);
CREATE TABLE ambient_codes (code TEXT PRIMARY KEY, name TEXT);
`

// openAmbientDB opens a database of its own in a file, so a transaction and
// the pool can both reach it.
func openAmbientDB(t testing.TB, name string) *orm.DB {
	t.Helper()
	sqlDB, err := sql.Open("sqlite3", fmt.Sprintf("file:%s/%s.db?_journal_mode=WAL&_busy_timeout=5000", t.TempDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDB.Close() })
	if _, err := sqlDB.Exec(ambientSchema); err != nil {
		t.Fatal(err)
	}
	return orm.Open(sqlDB, orm.SQLite())
}

// bodies joins the notes' bodies, failing the test on err:
// bodies(t)(q.All(ctx)).
func bodies(t *testing.T) func([]ambientNote, error) string {
	t.Helper()
	return func(notes []ambientNote, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, n := range notes {
			out = append(out, n.Body)
		}
		return strings.Join(out, ",")
	}
}

func mustCreate(t *testing.T, ctx context.Context, body string) *ambientNote {
	t.Helper()
	note := &ambientNote{Body: body}
	if _, err := orm.Model[ambientNote]().Create(ctx, note); err != nil {
		t.Fatal(err)
	}
	return note
}

// A query built with orm.Model runs on the connection its context carries,
// and a context that carries none fails with an error naming the fix.
func TestModelRunsOnTheContextsConnection(t *testing.T) {
	db := openAmbientDB(t, "main")
	ctx := orm.WithConnection(context.Background(), db)

	note := mustCreate(t, ctx, "first")
	if note.ID == 0 {
		t.Fatal("the generated key was not written back")
	}
	found, err := orm.Model[ambientNote]().Find(ctx, note.ID)
	if err != nil || found.Body != "first" {
		t.Fatalf("Find = %v, %v", found, err)
	}
	if n, err := orm.Model[ambientNote]().Count(ctx); err != nil || n != 1 {
		t.Fatalf("Count = %d, %v", n, err)
	}
	// The explicit handle's query is the same rows.
	if got := bodies(t)(db.Model[ambientNote]().All(context.Background())); got != "first" {
		t.Fatalf("db.Model sees %q", got)
	}

	for name, ctx := range map[string]context.Context{"Background": context.Background(), "nil": nil} {
		_, err := orm.Model[ambientNote]().All(ctx)
		if !errors.Is(err, orm.ErrNoConnection) {
			t.Fatalf("%s: All = %v, want ErrNoConnection", name, err)
		}
		if !strings.Contains(err.Error(), "orm.WithConnection / orm.UseConnection") {
			t.Fatalf("the error does not name the fix: %v", err)
		}
		if _, err := orm.Model[ambientNote]().Create(ctx, &ambientNote{}); !errors.Is(err, orm.ErrNoConnection) {
			t.Fatalf("%s: Create = %v, want ErrNoConnection", name, err)
		}
		if err := orm.Transaction(ctx, func(context.Context) error { return nil }); !errors.Is(err, orm.ErrNoConnection) {
			t.Fatalf("%s: Transaction = %v, want ErrNoConnection", name, err)
		}
		if _, err := orm.Exec(ctx, "SELECT 1"); !errors.Is(err, orm.ErrNoConnection) {
			t.Fatalf("%s: Exec = %v, want ErrNoConnection", name, err)
		}
	}
}

// Every terminal method resolves its connection from the context.
func TestModelTerminalsResolveFromContext(t *testing.T) {
	db := openAmbientDB(t, "main")
	ctx := orm.WithConnection(context.Background(), db)
	for i := 1; i <= 3; i++ {
		if _, err := orm.Model[ambientNote]().Create(ctx, &ambientNote{Body: fmt.Sprint("n", i), CreatedAt: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	q := orm.Model[ambientNote]()
	if got := bodies(t)(q.Latest().All(ctx)); got != "n3,n2,n1" {
		t.Fatalf("Latest = %q", got)
	}
	if got := bodies(t)(q.Oldest().All(ctx)); got != "n1,n2,n3" {
		t.Fatalf("Oldest = %q", got)
	}
	if got := bodies(t)(q.Latest("id").Limit(1).All(ctx)); got != "n3" {
		t.Fatalf("Latest(id) = %q", got)
	}
	if first, err := q.Oldest().First(ctx); err != nil || first.Body != "n1" {
		t.Fatalf("First = %v, %v", first, err)
	}
	if ok, err := q.Where(orm.Eq("body", "n2")).Exists(ctx); err != nil || !ok {
		t.Fatalf("Exists = %v, %v", ok, err)
	}
	if names, err := q.Oldest().Pluck[string](ctx, "body"); err != nil || strings.Join(names, ",") != "n1,n2,n3" {
		t.Fatalf("Pluck = %v, %v", names, err)
	}
	if sum, err := q.Sum[int64](ctx, "created_at"); err != nil || sum != 6 {
		t.Fatalf("Sum = %v, %v", sum, err)
	}
	if page, err := q.Oldest().Paginate(ctx, 2, 2); err != nil || page.Total != 3 || len(page.Items) != 1 || page.Items[0].Body != "n3" {
		t.Fatalf("Paginate = %+v, %v", page, err)
	}
	if page, err := q.Oldest().SimplePaginate(ctx, 1, 2); err != nil || !page.HasMore || len(page.Items) != 2 {
		t.Fatalf("SimplePaginate = %+v, %v", page, err)
	}
	if _, err := q.Where(orm.Eq("body", "n1")).UpdateAll(ctx, map[string]any{"body": "m1"}); err != nil {
		t.Fatal(err)
	}
	note, _ := q.Where(orm.Eq("body", "m1")).First(ctx)
	note.Body = "u1"
	if _, err := q.Update(ctx, note); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Upsert(ctx, &ambientNote{ID: note.ID, Body: "up1"}, []string{"id"}, "body"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateBatch(ctx, []*ambientNote{{Body: "b1"}, {Body: "b2"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Delete(ctx, note); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Where(orm.Eq("body", "b2")).DeleteAll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := bodies(t)(q.Oldest("id").All(ctx)); got != "n2,n3,b1" {
		t.Fatalf("after the writes: %q", got)
	}
	type row struct{ Body string }
	if rows, err := orm.Raw[row]("SELECT body FROM ambient_notes ORDER BY id").All(ctx); err != nil || len(rows) != 3 {
		t.Fatalf("Raw = %v, %v", rows, err)
	}
	if rows, err := q.Select("body").As[row]().Oldest("id").All(ctx); err != nil || len(rows) != 3 || rows[0].Body != "n2" {
		t.Fatalf("As = %v, %v", rows, err)
	}
	if _, err := orm.Exec(ctx, "DELETE FROM ambient_notes WHERE body = ?", "b1"); err != nil {
		t.Fatal(err)
	}
	if n, _ := q.Count(ctx); n != 2 {
		t.Fatalf("Count after Exec = %d", n)
	}
}

// Switching at each level: a whole request, a block and one query; the
// explicit handle ignores the context.
func TestSwitchingConnections(t *testing.T) {
	main, other, third := openAmbientDB(t, "main"), openAmbientDB(t, "other"), openAmbientDB(t, "third")
	mustCreate(t, orm.WithConnection(context.Background(), main), "main")
	mustCreate(t, orm.WithConnection(context.Background(), other), "other")
	mustCreate(t, orm.WithConnection(context.Background(), third), "third")

	// The request: a context carrying main, switched to other for the rest
	// of the request with UseConnection, and put back with what it returns.
	c := newSetterCtx()
	restoreMain := orm.UseConnection(c, main)
	if got := bodies(t)(orm.Model[ambientNote]().All(c)); got != "main" {
		t.Fatalf("request = %q", got)
	}
	restore := orm.UseConnection(c, other)
	for name, ctx := range map[string]context.Context{"c": c, "derived": context.WithValue(c, struct{}{}, 1)} {
		if got := bodies(t)(orm.Model[ambientNote]().All(ctx)); got != "other" {
			t.Fatalf("%s after UseConnection = %q", name, got)
		}
	}
	// A block.
	block := orm.WithConnection(c, third)
	if got := bodies(t)(orm.Model[ambientNote]().All(block)); got != "third" {
		t.Fatalf("block = %q", got)
	}
	// One query, whatever the context says; and the explicit handle.
	if got := bodies(t)(orm.Model[ambientNote]().On(main).All(block)); got != "main" {
		t.Fatalf("On = %q", got)
	}
	if got := bodies(t)(main.Model[ambientNote]().All(block)); got != "main" {
		t.Fatalf("db.Model = %q", got)
	}
	restore()
	if got := bodies(t)(orm.Model[ambientNote]().All(c)); got != "main" {
		t.Fatalf("after restore = %q", got)
	}
	restoreMain()
	if _, err := orm.Model[ambientNote]().All(c); !errors.Is(err, orm.ErrNoConnection) {
		t.Fatalf("after the last restore = %v, want ErrNoConnection", err)
	}
}

// With a replica, reads go to it; writes, locking reads, Raw and Exec go to
// the primary; and inside a transaction everything goes to the transaction.
func TestReplicaTakesReadsOnly(t *testing.T) {
	primary, replica := openAmbientDB(t, "primary"), openAmbientDB(t, "replica")
	mustCreate(t, orm.WithConnection(context.Background(), primary), "primary")
	mustCreate(t, orm.WithConnection(context.Background(), replica), "replica")

	ctx := orm.WithReplica(orm.WithConnection(context.Background(), primary), replica)
	q := orm.Model[ambientNote]()
	if got := bodies(t)(q.All(ctx)); got != "replica" {
		t.Fatalf("All = %q, want the replica's", got)
	}
	if n, _ := q.Count(ctx); n != 1 {
		t.Fatalf("Count = %d", n)
	}
	if _, err := q.Create(ctx, &ambientNote{Body: "written"}); err != nil {
		t.Fatal(err)
	}
	if got := bodies(t)(primary.Model[ambientNote]().Oldest("id").All(context.Background())); got != "primary,written" {
		t.Fatalf("the write went elsewhere: primary has %q", got)
	}
	type row struct{ Body string }
	if rows, _ := orm.Raw[row]("SELECT body FROM ambient_notes ORDER BY id").All(ctx); len(rows) != 2 {
		t.Fatalf("Raw read %v, want the primary's two rows", rows)
	}
	if rows, _ := orm.Raw[row]("SELECT body FROM ambient_notes").On(replica).All(ctx); len(rows) != 1 || rows[0].Body != "replica" {
		t.Fatalf("Raw.On(replica) read %v", rows)
	}
	// A locking read never goes to the replica; SQLite has no row locks, so
	// the refusal names the primary's dialect only after choosing it.
	if _, err := q.ForUpdate().All(ctx); !errors.Is(err, orm.ErrLockOutsideTransaction) {
		t.Fatalf("ForUpdate outside a transaction = %v", err)
	}
	if !orm.ResolvesToForTest(q.ForUpdate(), ctx, true, primary) || !orm.ResolvesToForTest(q, ctx, true, replica) || !orm.ResolvesToForTest(q, ctx, false, primary) {
		t.Fatal("a locking read, or a write, resolved to the replica")
	}
	err := orm.Transaction(ctx, func(ctx context.Context) error {
		if got := bodies(t)(q.Oldest("id").All(ctx)); got != "primary,written" {
			t.Errorf("a read inside the transaction = %q, want the primary's rows", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Replacing the connection drops the replica that belonged to the old one.
	if got := bodies(t)(q.All(orm.WithConnection(ctx, primary))); got != "primary,written" {
		t.Fatalf("WithConnection kept the replica: %q", got)
	}
	c := newSetterCtx()
	orm.UseConnection(c, primary)
	orm.UseReplica(c, replica)
	if got := bodies(t)(q.All(c)); got != "replica" {
		t.Fatalf("UseReplica: All = %q", got)
	}
}

// An ambient transaction commits, rolls back on error, and rolls back on a
// panic that carries on; queries made with its ctx join it.
func TestAmbientTransaction(t *testing.T) {
	db := openAmbientDB(t, "main")
	ctx := orm.WithConnection(context.Background(), db)

	err := orm.Transaction(ctx, func(ctx context.Context) error {
		mustCreate(t, ctx, "committed")
		if _, ok := orm.TxFrom(ctx); !ok {
			t.Error("TxFrom found no transaction inside one")
		}
		// Seen inside the transaction.
		if n, _ := orm.Model[ambientNote]().Count(ctx); n != 1 {
			t.Errorf("inside, Count = %d", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := orm.TxFrom(ctx); ok {
		t.Fatal("TxFrom found a transaction outside one")
	}
	failure := errors.New("no")
	if err := orm.Transaction(ctx, func(ctx context.Context) error {
		mustCreate(t, ctx, "rolled back")
		return failure
	}); err != failure {
		t.Fatalf("Transaction = %v, want fn's error", err)
	}
	func() {
		defer func() {
			if recover() != "boom" {
				t.Fatal("the panic did not carry on")
			}
		}()
		_ = orm.Transaction(ctx, func(ctx context.Context) error {
			mustCreate(t, ctx, "panicked")
			panic("boom")
		})
	}()
	if got := bodies(t)(orm.Model[ambientNote]().All(ctx)); got != "committed" {
		t.Fatalf("after commit, rollback and panic: %q", got)
	}

	// A context kept past its transaction fails clearly.
	var kept context.Context
	_ = orm.Transaction(ctx, func(ctx context.Context) error { kept = ctx; return nil })
	if _, err := orm.Model[ambientNote]().All(kept); !errors.Is(err, orm.ErrClosed) {
		t.Fatalf("a finished transaction's ctx = %v, want ErrClosed", err)
	}
}

// A nested Transaction is a savepoint: its failure undoes its own work and
// leaves the outer transaction to commit; what it would have announced or
// run after the commit is dropped with it.
func TestNestedTransactionIsASavepoint(t *testing.T) {
	db := openAmbientDB(t, "main")
	var observed []string
	var mu sync.Mutex
	db.Observe(func(_ context.Context, change orm.Change) {
		mu.Lock()
		defer mu.Unlock()
		observed = append(observed, change.Entity.(*ambientNote).Body)
	})
	ctx := orm.WithConnection(context.Background(), db)
	var after []string
	err := orm.Transaction(ctx, func(ctx context.Context) error {
		tx, _ := orm.TxFrom(ctx)
		mustCreate(t, ctx, "outer")
		_ = tx.AfterCommit(func(context.Context) error { after = append(after, "outer"); return nil })
		inner := orm.Transaction(ctx, func(ctx context.Context) error {
			mustCreate(t, ctx, "inner-failed")
			_ = tx.AfterCommit(func(context.Context) error { after = append(after, "inner-failed"); return nil })
			return errors.New("inner")
		})
		if inner == nil {
			t.Error("the inner error was lost")
		}
		if err := orm.Transaction(ctx, func(ctx context.Context) error {
			mustCreate(t, ctx, "inner-kept")
			return orm.Transaction(ctx, func(ctx context.Context) error {
				mustCreate(t, ctx, "innermost")
				return nil
			})
		}); err != nil {
			return err
		}
		func() {
			defer func() { _ = recover() }()
			_ = orm.Transaction(ctx, func(ctx context.Context) error {
				mustCreate(t, ctx, "inner-panicked")
				panic("inner")
			})
		}()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := bodies(t)(orm.Model[ambientNote]().Oldest("id").All(ctx)); got != "outer,inner-kept,innermost" {
		t.Fatalf("rows = %q", got)
	}
	if strings.Join(observed, ",") != "outer,inner-kept,innermost" {
		t.Fatalf("observed = %v", observed)
	}
	if strings.Join(after, ",") != "outer" {
		t.Fatalf("after-commit callbacks = %v", after)
	}

	// The outer transaction failing takes the released savepoints with it.
	_ = orm.Transaction(ctx, func(ctx context.Context) error {
		_ = orm.Transaction(ctx, func(ctx context.Context) error { mustCreate(t, ctx, "gone"); return nil })
		return errors.New("outer")
	})
	if n, _ := orm.Model[ambientNote]().Where(orm.Eq("body", "gone")).Count(ctx); n != 0 {
		t.Fatal("a savepoint outlived its transaction's rollback")
	}
}

// An explicit transaction joins the context with WithTx, and code taking
// only a context runs in it — tenant binding included.
func TestWithTxJoinsAnExplicitTransaction(t *testing.T) {
	db := openAmbientDB(t, "main")
	err := db.Transaction(context.Background(), func(tx *orm.Tx) error {
		ctx := orm.WithTx(context.Background(), tx)
		mustCreate(t, ctx, "in tx")
		return errors.New("roll back")
	})
	if err == nil {
		t.Fatal("expected the rollback error")
	}
	if n, _ := db.Model[ambientNote]().Count(context.Background()); n != 0 {
		t.Fatalf("the write escaped the explicit transaction: %d rows", n)
	}
}

// Subqueries built with orm.Model are rendered with the connection of the
// statement they are part of, whichever way that statement was built.
func TestModelSubqueries(t *testing.T) {
	db := openAmbientDB(t, "main")
	ctx := orm.WithConnection(context.Background(), db)
	ann, bob := &ambientAuthor{Name: "ann"}, &ambientAuthor{Name: "bob"}
	for _, a := range []*ambientAuthor{ann, bob} {
		if _, err := orm.Model[ambientAuthor]().Create(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []*ambientNote{{Body: "a1", AuthorID: ann.ID}, {Body: "a2", AuthorID: ann.ID}, {Body: "b1", AuthorID: bob.ID}} {
		if _, err := orm.Model[ambientNote]().Create(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	anns := orm.Model[ambientAuthor]().Select("id").Where(orm.Eq("name", "ann"))

	if got := bodies(t)(orm.Model[ambientNote]().Where(orm.InQuery("author_id", anns)).Oldest("id").All(ctx)); got != "a1,a2" {
		t.Fatalf("InQuery, ambient outer = %q", got)
	}
	if got := bodies(t)(db.Model[ambientNote]().Where(orm.InQuery("author_id", anns)).Oldest("id").All(context.Background())); got != "a1,a2" {
		t.Fatalf("InQuery, explicit outer = %q", got)
	}
	if got := bodies(t)(orm.Model[ambientNote]().Where(orm.Or(orm.Eq("body", "b1"), orm.NotInQuery("author_id", anns))).All(ctx)); got != "b1" {
		t.Fatalf("NotInQuery in Or = %q", got)
	}
	type counted struct {
		Name  string
		Notes int64
	}
	rows, err := orm.Model[ambientAuthor]().Select("name").SelectExpr(orm.Sub(
		orm.Model[ambientNote]().SelectExpr(orm.Expr("COUNT(*)")).Where(orm.ColEq("ambient_notes.author_id", "ambient_authors.id")),
	).As("notes")).OrderBy(orm.Asc("name")).As[counted]().All(ctx)
	if err != nil || len(rows) != 2 || rows[0].Notes != 2 || rows[1].Notes != 1 {
		t.Fatalf("Sub = %+v, %v", rows, err)
	}
	if _, err := orm.Model[ambientNote]().Where(orm.InQuery("author_id", anns)).
		UpdateAll(ctx, map[string]any{"author_id": orm.Sub(orm.Model[ambientAuthor]().Select("id").Where(orm.Eq("name", "bob")))}); err != nil {
		t.Fatal(err)
	}
	if n, _ := orm.Model[ambientNote]().Where(orm.Eq("author_id", bob.ID)).Count(ctx); n != 3 {
		t.Fatalf("after UpdateAll with a Sub value, bob has %d notes", n)
	}
	// SQL without a connection says so rather than rendering nothing silently.
	if _, _, err := orm.Model[ambientNote]().InsertSQL(&ambientNote{}); !errors.Is(err, orm.ErrNoConnection) {
		t.Fatalf("InsertSQL = %v, want ErrNoConnection", err)
	}
	if text, _ := orm.Model[ambientNote]().On(db).Where(orm.InQuery("author_id", anns)).SQL(); !strings.Contains(text, `IN (SELECT "id" FROM "ambient_authors"`) {
		t.Fatalf("SQL after On = %q", text)
	}
	if text, _ := orm.Model[ambientNote]().SQL(); text != "" {
		t.Fatalf("SQL of an unbound query = %q", text)
	}
}

// orm.Relation's handle runs on the context's connection and joins its
// transaction.
func TestAmbientRelation(t *testing.T) {
	db := openAmbientDB(t, "main")
	ctx := orm.WithConnection(context.Background(), db)
	note := mustCreate(t, ctx, "tagged")
	tag := &ambientTag{Name: "go"}
	err := orm.Transaction(ctx, func(ctx context.Context) error {
		if _, err := orm.Model[ambientTag]().Create(ctx, tag); err != nil {
			return err
		}
		return orm.Relation[ambientNote, ambientTag](note, "Tags").Attach(ctx, tag)
	})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := orm.Relation[ambientNote, ambientTag](note, "Tags").Count(ctx); err != nil || n != 1 {
		t.Fatalf("Count = %d, %v", n, err)
	}
	tags, err := orm.Relation[ambientNote, ambientTag](note, "Tags").Query().All(ctx)
	if err != nil || len(tags) != 1 || tags[0].Name != "go" {
		t.Fatalf("Query = %v, %v", tags, err)
	}
	if err := orm.Relation[ambientNote, ambientTag](note, "Tags").Load(ctx); err != nil || len(note.Tags) != 1 {
		t.Fatalf("Load = %v, %v", note.Tags, err)
	}
	if err := orm.Relation[ambientNote, ambientTag](note, "Tags").Load(context.Background()); !errors.Is(err, orm.ErrNoConnection) {
		t.Fatalf("Load without a connection = %v", err)
	}
}

type routeCtx struct {
	context.Context
	params map[string]string
}

func (r routeCtx) Param(name string) string { return r.params[name] }

// FromRoute reads the key as the model's key type; a malformed or missing
// one is ErrNotFound, which the application answers 404.
func TestFromRoute(t *testing.T) {
	db := openAmbientDB(t, "main")
	ctx := orm.WithConnection(context.Background(), db)
	note := mustCreate(t, ctx, "routed")
	if _, err := orm.Model[ambientCode]().Create(ctx, &ambientCode{Code: "abc", Name: "coded"}); err != nil {
		t.Fatal(err)
	}
	c := routeCtx{Context: ctx, params: map[string]string{"id": fmt.Sprint(note.ID), "bad": "x1", "missing": "999", "code": "abc"}}
	if got, err := orm.FromRoute[ambientNote](c, "id"); err != nil || got.Body != "routed" {
		t.Fatalf("FromRoute = %v, %v", got, err)
	}
	if got, err := orm.FromRoute[ambientCode](c, "code"); err != nil || got.Name != "coded" {
		t.Fatalf("FromRoute with a string key = %v, %v", got, err)
	}
	for _, name := range []string{"bad", "missing", "absent"} {
		if _, err := orm.FromRoute[ambientNote](c, name); !errors.Is(err, orm.ErrNotFound) {
			t.Fatalf("FromRoute(%s) = %v, want ErrNotFound", name, err)
		}
	}
	// The application maps it to 404.
	var notFound interface{ NotFound() bool }
	if _, err := orm.FromRoute[ambientNote](c, "bad"); !errors.As(err, &notFound) || !notFound.NotFound() {
		t.Fatalf("the error does not report NotFound: %v", err)
	}
}

// Queries on one context stay on its connection however many goroutines
// use their own contexts at once.
func TestParallelContextsStayApart(t *testing.T) {
	dbs := []*orm.DB{openAmbientDB(t, "p0"), openAmbientDB(t, "p1"), openAmbientDB(t, "p2")}
	var wg sync.WaitGroup
	for i, db := range dbs {
		wg.Go(func() {
			ctx := orm.WithConnection(context.Background(), db)
			for j := range 20 {
				if _, err := orm.Model[ambientNote]().Create(ctx, &ambientNote{Body: fmt.Sprint(i), CreatedAt: int64(j)}); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	for i, db := range dbs {
		notes, err := db.Model[ambientNote]().All(context.Background())
		if err != nil || len(notes) != 20 {
			t.Fatalf("db %d has %d notes, %v", i, len(notes), err)
		}
		for _, n := range notes {
			if n.Body != fmt.Sprint(i) {
				t.Fatalf("db %d holds a note from goroutine %s", i, n.Body)
			}
		}
	}
}

// A statement budget applies to a query in an ambient transaction too.
func TestBudgetInsideAmbientTransaction(t *testing.T) {
	db := openAmbientDB(t, "main")
	ctx := orm.WithConnection(context.Background(), db)
	err := orm.Transaction(ctx, func(ctx context.Context) error {
		_, err := orm.Model[ambientNote]().MaxExecutionTime(time.Second).All(ctx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// hookedAmbientNote counts its create hooks, to show orm.Create runs them.
type hookedAmbientNote struct {
	ID        int64 `orm:"primaryKey;autoIncrement"`
	Body      string
	AuthorID  int64
	CreatedAt time.Time
	hooks     []string `orm:"-"`
}

func (hookedAmbientNote) TableName() string { return "hooked_notes" }

func (n *hookedAmbientNote) BeforeCreate(context.Context) error {
	n.hooks = append(n.hooks, "before")
	return nil
}

func (n *hookedAmbientNote) AfterCreate(context.Context) error {
	n.hooks = append(n.hooks, "after")
	return nil
}

// orm.Create inserts a model it is given as any, on the context's connection
// or transaction, exactly as orm.Model[T]().Create does: hooks, timestamps
// and the generated key included.
func TestCreateInsertsAModelHeldAsAny(t *testing.T) {
	db := openAmbientDB(t, "create-any")
	if _, err := db.Exec(context.Background(), `CREATE TABLE hooked_notes (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT, author_id INTEGER, created_at DATETIME)`); err != nil {
		t.Fatal(err)
	}
	ctx := orm.WithConnection(context.Background(), db)

	var row any = &hookedAmbientNote{Body: "held as any", AuthorID: 7}
	if _, err := orm.Create(ctx, row); err != nil {
		t.Fatal(err)
	}
	note := row.(*hookedAmbientNote)
	if note.ID == 0 || note.CreatedAt.IsZero() || strings.Join(note.hooks, ",") != "before,after" {
		t.Fatalf("after orm.Create: id %d, created_at %v, hooks %v", note.ID, note.CreatedAt, note.hooks)
	}
	stored, err := orm.Model[hookedAmbientNote]().Find(ctx, note.ID)
	if err != nil || stored.Body != "held as any" || stored.AuthorID != 7 {
		t.Fatalf("stored %+v, %v", stored, err)
	}

	// In a transaction it joins it, and goes when it rolls back.
	_ = orm.Transaction(ctx, func(ctx context.Context) error {
		if _, err := orm.Create(ctx, &hookedAmbientNote{Body: "rolled back"}); err != nil {
			t.Error(err)
		}
		return errors.New("roll back")
	})
	if n, err := orm.Model[hookedAmbientNote]().Count(ctx); err != nil || n != 1 {
		t.Fatalf("Count = %d, %v; the row created in the rolled-back transaction stayed", n, err)
	}

	for _, bad := range []any{nil, hookedAmbientNote{}, (*hookedAmbientNote)(nil), new(int)} {
		if _, err := orm.Create(ctx, bad); err == nil {
			t.Errorf("orm.Create(%T) = nil, want an error", bad)
		}
	}
	if _, err := orm.Create(context.Background(), &hookedAmbientNote{}); !errors.Is(err, orm.ErrNoConnection) {
		t.Fatalf("orm.Create with no connection = %v, want ErrNoConnection", err)
	}
}
