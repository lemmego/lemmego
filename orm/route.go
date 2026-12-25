package orm

import (
	"context"
	"encoding"
	"fmt"
	"reflect"
	"strconv"
	"sync"
)

// Latest orders the query newest first: ORDER BY created_at DESC, or by the
// column named instead.
//
//	posts, err := orm.Model[models.Post]().Latest().Paginate(c, c.Page(), 15)
//	orm.Model[models.Event]().Latest("starts_at")
func (q *Query[T]) Latest(column ...string) *Query[T] {
	return q.OrderBy(Desc(timeColumn(column)))
}

// Oldest orders the query oldest first: ORDER BY created_at ASC, or by the
// column named instead.
func (q *Query[T]) Oldest(column ...string) *Query[T] {
	return q.OrderBy(Asc(timeColumn(column)))
}

func timeColumn(column []string) string {
	if len(column) > 0 && column[0] != "" {
		return column[0]
	}
	return "created_at"
}

// RouteContext is a request that carries path parameters and a connection:
// *app.Ctx.
type RouteContext interface {
	context.Context
	Param(name string) string
}

// FromRoute loads the T whose primary key is the route parameter name, on
// the request's connection:
//
//	r.Get("/posts/{id}", func(c app.Context) error {
//	    post, err := orm.FromRoute[models.Post](c, "id")
//	    if err != nil {
//	        return err // a missing post, or an id that is not one, answers 404
//	    }
//	    return c.JSON(post)
//	})
//
// The parameter is read as the key's own type: an integer key from decimal
// digits, a string key as it is, and a key type that implements
// encoding.TextUnmarshaler — a UUID — through it. A parameter that cannot be
// a key matches no row, so both it and a key with no row return an error
// wrapping ErrNotFound, which the application answers 404. T must have a
// single-column primary key.
func FromRoute[T any](c RouteContext, name string) (*T, error) {
	info, err := modelInfoFor(reflect.TypeFor[T]())
	if err != nil {
		return nil, err
	}
	if len(info.PrimaryKeys) != 1 {
		return nil, fmt.Errorf("orm: FromRoute needs %s to have a single-column primary key, and it has %d", info.Type, len(info.PrimaryKeys))
	}
	parse := routeKeyParser(info.PrimaryKeys[0].Type)
	if parse == nil {
		return nil, fmt.Errorf("orm: FromRoute cannot read %s's %s key from a route parameter; implement encoding.TextUnmarshaler on it, or read the parameter yourself and call Find",
			info.Type, info.PrimaryKeys[0].Type)
	}
	raw := c.Param(name)
	key, ok := parse(raw)
	if !ok {
		return nil, fmt.Errorf("%w: %s %q is not a %s key", ErrNotFound, name, raw, info.Type)
	}
	return Model[T]().Find(c, key)
}

// routeKeyParsers caches, by key type, how a route parameter is read as a
// key: the type is inspected once, not on every request.
var routeKeyParsers sync.Map // reflect.Type → func(string) (any, bool)

// routeKeyParser returns nil for a key type a route parameter cannot be
// read as.
func routeKeyParser(t reflect.Type) func(string) (any, bool) {
	if parse, ok := routeKeyParsers.Load(t); ok {
		return parse.(func(string) (any, bool))
	}
	parse := newRouteKeyParser(t)
	routeKeyParsers.Store(t, parse)
	return parse
}

func newRouteKeyParser(t reflect.Type) func(string) (any, bool) {
	if reflect.PointerTo(t).Implements(reflect.TypeFor[encoding.TextUnmarshaler]()) {
		return func(raw string) (any, bool) {
			key := reflect.New(t)
			if raw == "" || key.Interface().(encoding.TextUnmarshaler).UnmarshalText([]byte(raw)) != nil {
				return nil, false
			}
			return key.Elem().Interface(), true
		}
	}
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		bits := t.Bits()
		return func(raw string) (any, bool) {
			key, err := strconv.ParseInt(raw, 10, bits)
			return key, err == nil
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		bits := t.Bits()
		return func(raw string) (any, bool) {
			key, err := strconv.ParseUint(raw, 10, bits)
			return key, err == nil
		}
	case reflect.String:
		return func(raw string) (any, bool) { return raw, raw != "" }
	}
	return nil
}
