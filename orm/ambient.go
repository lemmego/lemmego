package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strconv"

	"lemmego.org/ctxkey"
)

// ErrNoConnection reports a query with no connection to run on: built with
// orm.Model[T]() (or orm.Raw, orm.Exec, orm.Transaction) and given a context
// that carries none. A request's context, a job's, a command's and apptest's
// carry the application's default connection once the ORM connector has
// booted; context.Background() carries nothing.
var ErrNoConnection = errors.New("orm: no database connection in this context: " +
	"pass the request context, or use orm.WithConnection / orm.UseConnection")

// ambientKey is the one context key the ORM resolves a connection from. A
// *app.Ctx answers it from a field, so a query made with c finds its
// connection in constant time without walking the request context's chain.
var ambientKey = ctxkey.New("orm.connection")

// ambient is what a context says about the database: the connection writes
// go to, the replica reads may go to, and the transaction everything joins.
//
// It is never changed once a context carries it. Switching makes a new one,
// so a context handed to a goroutine keeps what it was given.
type ambient struct {
	conn    *DB
	replica *DB
	tx      *Tx
}

// handle is what a query runs on once it is bound.
type handle struct {
	db   *DB
	exec executor
	sink changeSink
}

func ambientOf(ctx context.Context) *ambient {
	if ctx == nil {
		return nil
	}
	a, _ := ctx.Value(ambientKey).(*ambient)
	return a
}

// resolve picks the handle a query made with ctx runs on. Inside a
// transaction everything runs on it; otherwise a read that takes no lock
// goes to the replica when there is one, and everything else to the
// connection.
func resolve(ctx context.Context, read bool) (handle, error) {
	a := ambientOf(ctx)
	switch {
	case a == nil:
		return handle{}, ErrNoConnection
	case a.tx != nil:
		if a.tx.closed.Load() {
			return handle{}, fmt.Errorf("%w: the transaction in this context has finished", ErrClosed)
		}
		return handle{db: a.tx.db, exec: a.tx.executor(), sink: a.tx}, nil
	case read && a.replica != nil:
		return handle{db: a.replica, exec: a.replica.executor()}, nil
	case a.conn != nil:
		return handle{db: a.conn, exec: a.conn.executor(), sink: a.conn}, nil
	}
	return handle{}, ErrNoConnection
}

// Model starts a typed query bound to no connection: each terminal method
// runs it on the connection, replica or transaction the context it is given
// carries.
//
//	posts, err := orm.Model[models.Post]().Where(orm.Eq("published", true)).Latest().All(c)
//
// It is the same *Query[T] that db.Model[T]() returns, so everything a query
// can do, this one can; only where it runs differs. db.Model[T]() keeps its
// own connection and ignores the context's, and .On(conn) binds this one to
// conn. A query whose context carries no connection fails with
// ErrNoConnection.
func Model[T any]() *Query[T] {
	return newUnboundQuery[T]()
}

// On binds the query to conn, as conn.Model[T]() would have: it runs there
// whatever connection or transaction the context carries.
//
//	rows, err := orm.Model[models.Order]().On(analytics).Where(...).All(c)
func (q *Query[T]) On(conn *DB) *Query[T] { return as[T](q.state.on(conn)) }

func (q *queryState) on(conn *DB) *queryState {
	next := q.clone()
	if conn == nil {
		next.err = errors.New("orm: On needs a connection")
		return next
	}
	next.attach(handle{db: conn, exec: conn.executor(), sink: conn}, false)
	return next
}

// bind returns the query bound to what it runs on: itself when it already
// is, otherwise a copy bound to the handle ctx resolves. read says the
// terminal only reads, which lets a replica answer it unless it locks rows.
func (q *queryState) bind(ctx context.Context, read bool) (*queryState, error) {
	if q.db != nil && !q.lazy {
		return q, nil
	}
	if q.err != nil {
		return nil, q.err
	}
	next := *q
	if err := next.bindOwned(ctx, read); err != nil {
		return nil, err
	}
	return &next, nil
}

// bindOwned binds q itself, which the caller has just cloned and nothing
// else holds — First and Find do, saving bind's copy.
func (q *queryState) bindOwned(ctx context.Context, read bool) error {
	if q.db != nil && !q.lazy {
		return nil
	}
	if q.err != nil {
		return q.err
	}
	h, ambient := q.handle(), q.db == nil
	if ambient {
		var err error
		if h, err = resolve(ctx, read && q.lock.Strength == LockNone); err != nil {
			return err
		}
	}
	q.attach(h, ambient)
	return q.err
}

// attach binds the query to h: the handle and its dialect, the tenant its
// transaction is bound to, and the subqueries made from orm.Model[T]() that
// were waiting to know where they run.
func (q *queryState) attach(h handle, ambient bool) {
	q.db, q.executor, q.dialect, q.changeSink = h.db, h.exec, h.db.dialect, h.sink
	if q.tenantColumn != "" {
		binding := tenantOf(h.exec)
		if binding == nil {
			hint := "use DB.TenantTx"
			if ambient {
				hint = "run it inside a tenant transaction: DB.TenantTx, and orm.WithTx to make that transaction the context's"
			}
			q.err = fmt.Errorf("%w: %s (%s)", ErrNoTenant, q.table, hint)
			return
		}
		q.tenantValue = binding.Value
	}
	if q.lazy {
		q.lazy = false
		q.preds = bindPredicates(q.preds, h)
		q.having = bindPredicates(q.having, h)
		q.selectExprs = bindExprs(q.selectExprs, h)
		q.groupExprs = bindExprs(q.groupExprs, h)
		if len(q.joins) > 0 {
			joins := make([]joinClause, len(q.joins))
			for i, join := range q.joins {
				join.on = bindPredicate(join.on, h)
				joins[i] = join
			}
			q.joins = joins
		}
		if q.from != nil && q.from.bind != nil {
			q.from = q.from.bind(h)
		}
	}
}

// addLazy records that a builder method added a subquery built from
// orm.Model[T](). A query that already knows its handle binds it at once, so
// its SQL is whole before it runs; one built with orm.Model binds it with
// everything else when it runs.
func (q *queryState) addLazy(added bool) {
	if !added {
		return
	}
	q.lazy = true
	if q.db != nil && q.err == nil {
		q.attach(q.handle(), false)
	}
}

// newUnboundQuery builds what a query knows from T alone: its table, its
// soft-delete column and its tenant column. What it runs on is attached by
// newQuery, On, or a terminal method's bind.
func newUnboundQuery[T any]() *Query[T] {
	query := &Query[T]{}
	query.state.initUnbound(reflect.TypeFor[T]())
	return query
}

// initUnbound is newUnboundQuery's body, which needs only the model's type:
// compiled once rather than once per model, and filled in place.
func (q *queryState) initUnbound(model reflect.Type) {
	q.model = model
	info, err := modelInfoFor(q.model)
	if errors.Is(err, errNoMappableFields) {
		// A table-only query: Model[struct{}]().Table("sessions") deletes,
		// updates, counts and checks rows without a struct to hold them.
		// What reads a row into T, or writes one from it, still needs the
		// fields and says so then. A struct with no fields has no tenant
		// key or soft-delete column either, so neither filter applies.
		q.table = resolveTableName(model)
		return
	}
	if err != nil {
		q.err = err
		return
	}
	q.table = info.Table
	if info.SoftDelete != nil {
		q.softDeleteColumn = info.SoftDelete.Column
	}
	if info.TenantKey != nil {
		// Its value comes from the handle the query is bound to, and a
		// handle with no tenant fails the query closed: see attach.
		q.tenantColumn = info.TenantKey.Column
	}
}

// Create inserts entity — a pointer to any model — on the transaction or
// connection ctx carries, as orm.Model[T]().Create(ctx, entity) does for a T
// known where it is written: the hooks run, the timestamps and the tenant
// are stamped, and a generated key is written back.
//
//	err := orm.Create(ctx, row) // row is a *models.Post held as any
//
// It is for code that handles models of many types without naming them —
// test factories, seeders, importers — and costs one model lookup by type,
// cached after the first.
func Create(ctx context.Context, entity any) (sql.Result, error) {
	typ := reflect.TypeOf(entity)
	if typ == nil || typ.Kind() != reflect.Pointer || typ.Elem().Kind() != reflect.Struct {
		return nil, fmt.Errorf("orm: Create needs a pointer to a model struct, not %T", entity)
	}
	if reflect.ValueOf(entity).IsNil() {
		return nil, fmt.Errorf("orm: cannot insert a nil %s", typ)
	}
	var query queryState
	query.initUnbound(typ.Elem())
	if err := query.bindOwned(ctx, false); err != nil {
		return nil, err
	}
	return query.create(ctx, entity)
}

// unbound is the error a method that renders SQL without a context returns
// for a query bound to no connection yet: the dialect decides the SQL.
func (q *queryState) unbound() error {
	if q.db == nil && q.err == nil {
		return fmt.Errorf("%w (the query was built with orm.Model and no dialect is known until it runs: bind it with .On(conn) to render its SQL)", ErrNoConnection)
	}
	return nil
}

// bindPredicates binds the subqueries in predicates that were built from
// orm.Model[T]() to h. Predicates with none come back as they were.
func bindPredicates(predicates []Predicate, h handle) []Predicate {
	if !predicatesNeedBinding(predicates) {
		return predicates
	}
	out := make([]Predicate, len(predicates))
	for i, predicate := range predicates {
		out[i] = bindPredicate(predicate, h)
	}
	return out
}

func bindPredicate(predicate Predicate, h handle) Predicate {
	if predicate.sub != nil && predicate.sub.bind != nil {
		predicate.sub = predicate.sub.bind(h)
	}
	if expression, ok := comparedExpression(predicate); ok && expression.needsBinding() {
		predicate.args = []any{expression.bindTo(h)}
	}
	if len(predicate.parts) > 0 {
		predicate.parts = bindPredicates(predicate.parts, h)
	}
	return predicate
}

func bindExprs(expressions []SQLExpr, h handle) []SQLExpr {
	if !exprsNeedBinding(expressions) {
		return expressions
	}
	out := make([]SQLExpr, len(expressions))
	for i, expression := range expressions {
		out[i] = expression.bindTo(h)
	}
	return out
}

// predicatesNeedBinding reports whether any predicate holds a subquery
// built from orm.Model[T]() that is not bound yet.
func predicatesNeedBinding(predicates []Predicate) bool {
	for _, predicate := range predicates {
		if predicate.sub != nil && predicate.sub.bind != nil {
			return true
		}
		if expression, ok := comparedExpression(predicate); ok && expression.needsBinding() {
			return true
		}
		if predicatesNeedBinding(predicate.parts) {
			return true
		}
	}
	return false
}

func exprsNeedBinding(expressions []SQLExpr) bool {
	for _, expression := range expressions {
		if expression.needsBinding() {
			return true
		}
	}
	return false
}

func (e SQLExpr) needsBinding() bool { return e.sub != nil && e.sub.bind != nil }

// bindTo binds the expression's subquery, as Sub built it once bound.
func (e SQLExpr) bindTo(h handle) SQLExpr {
	if !e.needsBinding() {
		return e
	}
	e.sub = e.sub.bind(h)
	e.SQL, e.Args = "("+e.sub.sql+")", e.sub.args
	return e
}

// bindValues binds the subqueries among an UpdateAll's values.
func bindValues(values map[string]any, h handle) map[string]any {
	var out map[string]any
	for column, value := range values {
		expression, ok := value.(SQLExpr)
		if !ok || !expression.needsBinding() {
			continue
		}
		if out == nil {
			out = make(map[string]any, len(values))
			for c, v := range values {
				out[c] = v
			}
		}
		out[column] = expression.bindTo(h)
	}
	if out == nil {
		return values
	}
	return out
}

// bindAssignments binds the subqueries among an upsert's assignments.
func bindAssignments(assignments map[string]SQLExpr, h handle) map[string]SQLExpr {
	var out map[string]SQLExpr
	for column, expression := range assignments {
		if !expression.needsBinding() {
			continue
		}
		if out == nil {
			out = make(map[string]SQLExpr, len(assignments))
			for c, v := range assignments {
				out[c] = v
			}
		}
		out[column] = expression.bindTo(h)
	}
	if out == nil {
		return assignments
	}
	return out
}

func (q *queryState) handle() handle {
	return handle{db: q.db, exec: q.executor, sink: q.changeSink}
}

// Raw starts a hand-written typed query bound to no connection: All and
// First run it in the context's transaction, or on its connection — never
// its replica, since a hand-written statement may write; .On(replica) sends
// it there. Placeholders are written ? on every database, as DB.Raw's are.
//
//	rows, err := orm.Raw[Totals]("SELECT user_id, SUM(cents) AS cents FROM orders GROUP BY user_id").All(c)
//
// A query built with the builder is an argument like any other, written in
// with orm.Sub, rendered in the same transaction and with the same tenant
// the statement runs with:
//
//	paid := orm.Model[Order]().Select("user_id", "cents").Where(orm.Eq("paid", true))
//	rows, err := orm.Raw[Totals]("SELECT u.id, COALESCE(SUM(p.cents), 0) AS cents FROM users u "+
//	    "LEFT JOIN (?) p ON p.user_id = u.id GROUP BY u.id", orm.Sub(paid)).All(c)
func Raw[T any](query string, args ...any) *RawQuery[T] {
	return &RawQuery[T]{query: query, args: append([]any(nil), args...)}
}

// Exec runs a hand-written statement in ctx's transaction, or on its
// connection. Placeholders are written ? on every database, as DB.Raw's are:
//
//	orm.Exec(ctx, "DELETE FROM sessions WHERE user_id = ? AND id NOT IN (?)", userID, orm.InList(keep))
//
// An orm.Sub(q) argument writes q's SELECT in place of its ?, as Raw does.
func Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	h, err := resolve(ctx, false)
	if err != nil {
		return nil, err
	}
	if args, err = spliced(h, args); err != nil {
		return nil, err
	}
	query, args, err = rebind(h.db.dialect, query, args)
	if err != nil {
		return nil, err
	}
	result, err := h.exec.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, h.db.dialect.ClassifyError(err)
	}
	return result, nil
}

// WithConnection returns a copy of ctx whose queries run on conn: a block of
// work against another database.
//
//	ctx := orm.WithConnection(c, reports)
//	rows, err := orm.Model[models.Sale]().All(ctx)
//
// It replaces everything the context said about the database — a replica
// set for the old connection does not follow, and a transaction open on it
// is not joined. For a whole request, use UseConnection.
func WithConnection(ctx context.Context, conn *DB) context.Context {
	return context.WithValue(ctx, ambientKey, &ambient{conn: conn})
}

// WithReplica returns a copy of ctx whose reads run on replica: All, First,
// Find, Count, Exists, Pluck, the aggregates, Paginate and SimplePaginate,
// and the relations they load. Writes, locking reads (ForUpdate, ForShare),
// Raw and Exec stay on the context's connection, and inside a transaction
// everything runs in the transaction — a replica cannot see what it has
// written. A replica lags its primary: a read that must see a write the
// request just made belongs in a transaction or on the connection
// (.On(conn)).
func WithReplica(ctx context.Context, replica *DB) context.Context {
	next := ambient{replica: replica}
	if current := ambientOf(ctx); current != nil {
		next.conn, next.tx = current.conn, current.tx
	}
	return context.WithValue(ctx, ambientKey, &next)
}

// WithTx returns a copy of ctx whose queries join tx — for a transaction
// opened explicitly (DB.Transaction, DB.TenantTx, DB.Begin) that code taking
// only a context should run in. A nested orm.Transaction in it is a
// savepoint of tx.
func WithTx(ctx context.Context, tx *Tx) context.Context {
	next := &ambient{tx: tx}
	if tx != nil {
		next.conn = tx.db
	}
	return context.WithValue(ctx, ambientKey, next)
}

// TxFrom returns the transaction ctx's queries join, if any: for
// AfterCommit, or a Savepoint of your own.
func TxFrom(ctx context.Context) (*Tx, bool) {
	if a := ambientOf(ctx); a != nil && a.tx != nil {
		return a.tx, true
	}
	return nil, false
}

// ContextSetter is a request context whose values can be replaced for the
// rest of the request: *app.Ctx.
type ContextSetter interface {
	context.Context
	SetValue(key *ctxkey.Key, value any)
}

// UseConnection makes conn the connection for the rest of the request c,
// as a middleware choosing a database per tenant does:
//
//	func TenantDB(c app.Context) error {
//	    orm.UseConnection(c, tenants.DB(c))
//	    return c.Next()
//	}
//
// Everything that runs with c afterwards — and every context derived from c
// or c.RequestContext() — runs its queries on conn. It returns a function
// that puts back what c carried before, for a middleware that wants to.
func UseConnection(c ContextSetter, conn *DB) (restore func()) {
	return use(c, &ambient{conn: conn})
}

// UseReplica makes replica the read connection for the rest of the request
// c, as WithReplica does for a block. It returns a function that puts back
// what c carried before.
func UseReplica(c ContextSetter, replica *DB) (restore func()) {
	next := ambient{replica: replica}
	if current := ambientOf(c); current != nil {
		next.conn, next.tx = current.conn, current.tx
	}
	return use(c, &next)
}

// UseTx makes tx the transaction every query with c joins until restore is
// called, as WithTx does for a block. A middleware that opens a transaction
// around the rest of the request calls it inside, and restore before the
// transaction ends:
//
//	return db.TenantTx(c, tenantID, func(tx *orm.Tx) error {
//	    defer orm.UseTx(c, tx)()
//	    return c.Next()
//	})
func UseTx(c ContextSetter, tx *Tx) (restore func()) {
	next := &ambient{tx: tx}
	if tx != nil {
		next.conn = tx.db
	}
	return use(c, next)
}

func use(c ContextSetter, next *ambient) func() {
	previous := ambientOf(c)
	c.SetValue(ambientKey, next)
	return func() {
		if previous == nil {
			c.SetValue(ambientKey, nil)
			return
		}
		c.SetValue(ambientKey, previous)
	}
}

// ContextEntry is the context key and value that make conn the connection
// of a context carrying them, for wiring a default connection into every
// context an application hands out:
//
//	p.SetContextValue(orm.ContextEntry(db))
//
// The ORM connector does this for the application's connection at boot.
func ContextEntry(conn *DB) (*ctxkey.Key, any) {
	return ambientKey, &ambient{conn: conn}
}

// Transaction runs fn in a transaction on ctx's connection, and every query
// made with the ctx fn is given joins it — orm.Model[T]() queries, Raw and
// Exec, and the transactions nested in it — with no transaction parameter:
//
//	err := orm.Transaction(c, func(ctx context.Context) error {
//	    if _, err := orm.Model[models.Order]().Create(ctx, &order); err != nil {
//	        return err
//	    }
//	    _, err := orm.Model[models.Stock]().Where(orm.Eq("sku", order.SKU)).
//	        UpdateAll(ctx, map[string]any{"count": orm.Expr("count - ?", 1)})
//	    return err
//	})
//
// It commits when fn returns nil, and rolls back when fn returns an error or
// panics (the panic carries on).
//
// Called with a request's c (*app.Ctx, or any ContextSetter), it also
// switches c to the transaction until fn returns, so a query made with the c
// fn captured joins it as well, and puts back what c carried before the
// transaction commits or rolls back. Called with any other context, only
// the ctx fn is given joins: a query made with the outer context runs
// outside the transaction, so use the ctx fn is given.
//
// Called inside a transaction, it nests as a savepoint: an error or panic in
// the inner fn rolls back what it did and leaves the outer transaction
// open, to commit or roll back as a whole; the inner work is committed only
// when the outer transaction is. Changes observers would be told of and
// AfterCommit callbacks registered inside a savepoint that rolls back are
// dropped with it.
//
// A transaction belongs to one goroutine: do not hand fn's ctx — or c,
// while fn runs — to goroutines that query concurrently. A transaction is
// one connection running one statement at a time, and a statement started
// on it while another of its statements runs is refused with
// ErrConcurrentTx. Postgres, MySQL, MariaDB, SQLite and libSQL all keep
// savepoints.
func Transaction(ctx context.Context, fn func(ctx context.Context) error) error {
	current := ambientOf(ctx)
	switch {
	case current == nil || (current.tx == nil && current.conn == nil):
		return ErrNoConnection
	case current.tx != nil:
		return savepoint(ctx, current.tx, fn)
	}
	tx, err := current.conn.beginTx(ctx, nil)
	if err != nil {
		return err
	}
	ormTx := &Tx{db: current.conn, tx: tx}
	inTx := &ambient{conn: current.conn, replica: current.replica, tx: ormTx}
	inner := context.WithValue(ctx, ambientKey, inTx)
	// A request's *app.Ctx is switched to the transaction too, so a query
	// made with the c fn captured joins it rather than running beside it.
	// What it carried before is put back before the transaction ends — on
	// commit, error and panic alike — so nothing made with c afterwards
	// reaches the finished transaction.
	restore := func() {}
	if setter, ok := ctx.(ContextSetter); ok {
		restore = use(setter, inTx)
	}
	finished := false
	defer func() {
		// A panic — or runtime.Goexit, which recover does not see — leaves
		// finished false: roll back, and let it carry on.
		if !finished {
			restore()
			_ = ormTx.Rollback()
		}
	}()
	if err := fn(inner); err != nil {
		finished = true
		restore()
		_ = ormTx.Rollback()
		return err
	}
	finished = true
	restore()
	return ormTx.CommitContext(ctx)
}

// savepoint runs fn inside tx as a savepoint, released when fn succeeds and
// rolled back to when it fails or panics.
func savepoint(ctx context.Context, tx *Tx, fn func(ctx context.Context) error) error {
	if tx.closed.Load() {
		return fmt.Errorf("%w: the transaction in this context has finished", ErrClosed)
	}
	tx.mu.Lock()
	tx.savepoints++
	name := "orm_savepoint_" + strconv.Itoa(tx.savepoints)
	changes, callbacks := len(tx.changes), len(tx.afterCommit)
	tx.mu.Unlock()
	if err := tx.Savepoint(ctx, name); err != nil {
		return err
	}
	undo := func() {
		if tx.closed.Load() {
			return
		}
		_ = tx.RollbackTo(context.WithoutCancel(ctx), name)
		_ = tx.ReleaseSavepoint(context.WithoutCancel(ctx), name)
		tx.mu.Lock()
		tx.changes = tx.changes[:min(changes, len(tx.changes))]
		tx.afterCommit = tx.afterCommit[:min(callbacks, len(tx.afterCommit))]
		tx.mu.Unlock()
	}
	finished := false
	defer func() {
		if !finished {
			undo()
		}
	}()
	if err := fn(ctx); err != nil {
		finished = true
		undo()
		return err
	}
	finished = true
	return tx.ReleaseSavepoint(ctx, name)
}
