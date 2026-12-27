package orm

import (
	"context"
	"errors"
	"fmt"

	"lemmego.org/db/sqlbind"
)

// Hand-written SQL takes a query built with the builder as an argument —
// orm.Sub(q), orm.SubProjection(p) — written in place of its ? when the
// statement runs: rendered on the handle the statement runs on, so a query
// built with orm.Model[T]() is in the statement's transaction and filtered
// by its tenant, and with its arguments bound where it stands.

// spliced returns args with each query among them rendered for h as a
// fragment the rewrite writes in place of its ?. args is returned as it is,
// without allocating, when none is a query.
func spliced(h handle, args []any) ([]any, error) {
	at := -1
	for i, arg := range args {
		if e, ok := arg.(SQLExpr); ok && e.whole != nil {
			at = i
			break
		}
	}
	if at < 0 {
		return args, nil
	}
	out := append([]any(nil), args...)
	for i := at; i < len(out); i++ {
		e, ok := out[i].(SQLExpr)
		if !ok || e.whole == nil {
			continue
		}
		fragment, err := e.fragment(h)
		if err != nil {
			return nil, err
		}
		out[i] = fragment
	}
	return out, nil
}

// fragment renders the query Sub made as hand-written SQL takes it.
func (e SQLExpr) fragment(h handle) (sqlbind.Fragment, error) {
	if e.err != nil {
		return sqlbind.Fragment{}, e.err
	}
	if e.alias != "" {
		return sqlbind.Fragment{}, fmt.Errorf("orm: a subquery written into hand-written SQL takes its alias there, not from As(%q): write (?) AS %s", e.alias, e.alias)
	}
	sub := e.whole
	if sub.bind != nil {
		if h.db == nil {
			return sqlbind.Fragment{}, ErrNoConnection
		}
		sub = sub.bind(h)
	}
	if sub.err != nil {
		return sqlbind.Fragment{}, sub.err
	}
	return sqlbind.FragmentOf(sub.sql, sub.args...), nil
}

// SQLOf renders q as it would run with ctx — on the connection or in the
// transaction ctx carries, with that database's placeholders and the tenant
// its transaction is bound to — for a query built with orm.Model[T](),
// whose SQL method has no connection to render it for. A query already
// bound to a connection renders as its SQL method does, with the error SQL
// leaves out.
//
//	sql, args, err := orm.SQLOf(c, orm.Model[Order]().Where(orm.Eq("paid", true)))
//
// To use a query inside hand-written SQL, pass orm.Sub(q) to Raw or Exec
// rather than splicing this text: the statement then renders it on its own
// connection and numbers its placeholders with its own.
func SQLOf[T any](ctx context.Context, q *Query[T]) (string, []any, error) {
	if q == nil {
		return "", nil, errors.New("orm: SQLOf needs a query")
	}
	bound, err := q.state.bind(ctx, false)
	if err != nil {
		return "", nil, err
	}
	return bound.buildSelect("")
}
