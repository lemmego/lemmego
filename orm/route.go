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
func (q *Query[T]) Latest(column ...string) *Query[T] { return as[T](q.state.latest(column, true)) }

// Oldest orders the query oldest first: ORDER BY created_at ASC, or by the
// column named instead.
func (q *Query[T]) Oldest(column ...string) *Query[T] { return as[T](q.state.latest(column, false)) }

// latest orders by column, created_at when it names none: newest first, or
// oldest first.
func (q *queryState) latest(column []string, newest bool) *queryState {
	ordering := Asc(timeColumn(column))
	if newest {
		ordering = Desc(timeColumn(column))
	}
	return q.orderBy([]Ordering{ordering})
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

// ParseKey reads raw as T's single-column primary key, the way FromRoute
// reads a route parameter: an integer key from decimal digits, a string key as
// it is, and a key type implementing encoding.TextUnmarshaler through it. A
// raw value that cannot be a key is an error wrapping ErrNotFound — there is
// no row with it. Code that keeps a key as a string (a session, a token's
// subject) reads it back with this:
//
//	key, err := orm.ParseKey[models.User](id)
//	user, err := orm.Model[models.User]().Find(ctx, key)
func ParseKey[T any](raw string) (any, error) {
	info, err := modelInfoFor(reflect.TypeFor[T]())
	if err != nil {
		return nil, err
	}
	if len(info.PrimaryKeys) != 1 {
		return nil, fmt.Errorf("orm: ParseKey needs %s to have a single-column primary key, and it has %d", info.Type, len(info.PrimaryKeys))
	}
	parse := routeKeyParser(info.PrimaryKeys[0].Type)
	if parse == nil {
		return nil, fmt.Errorf("orm: ParseKey cannot read %s's %s key from a string; implement encoding.TextUnmarshaler on it",
			info.Type, info.PrimaryKeys[0].Type)
	}
	key, ok := parse(raw)
	if !ok {
		return nil, fmt.Errorf("%w: %q is not a %s key", ErrNotFound, raw, info.Type)
	}
	return key, nil
}

// FormatKey returns row's single-column primary key as the string ParseKey
// reads back: decimal for an integer, the string itself, or the key's
// encoding.TextMarshaler (or fmt.Stringer) form. A zero key is an error,
// since it names no row.
func FormatKey[T any](row *T) (string, error) {
	info, err := modelInfoFor(reflect.TypeFor[T]())
	if err != nil {
		return "", err
	}
	if len(info.PrimaryKeys) != 1 {
		return "", fmt.Errorf("orm: FormatKey needs %s to have a single-column primary key, and it has %d", info.Type, len(info.PrimaryKeys))
	}
	if row == nil {
		return "", fmt.Errorf("orm: FormatKey of a nil %s", info.Type)
	}
	field := reflect.ValueOf(row).Elem().FieldByIndex(info.PrimaryKeys[0].Index)
	if field.IsZero() {
		return "", fmt.Errorf("orm: %s has no %s yet", info.Type, info.PrimaryKeys[0].Column)
	}
	switch key := field.Interface().(type) {
	case encoding.TextMarshaler:
		text, err := key.MarshalText()
		return string(text), err
	case fmt.Stringer:
		return key.String(), nil
	}
	switch field.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(field.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(field.Uint(), 10), nil
	case reflect.String:
		return field.String(), nil
	}
	return "", fmt.Errorf("orm: FormatKey cannot write %s's %s key as a string", info.Type, field.Type())
}
