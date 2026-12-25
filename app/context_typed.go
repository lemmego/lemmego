package app

import (
	"encoding"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"reflect"
	"strconv"

	"lemmego.org/session"
)

// The typed reads on a request.
//
// Each is a generic method, which Go allows on a concrete type and never on
// an interface: that is why they are on *Ctx and absent from GetSetter,
// SessionGetSetter and ParamQueryResolver. Code that accepts one of those
// smaller interfaces keeps the untyped forms.

// GetAs returns the request-scoped value stored under key as a T, and false
// when there is none or it is something else.
//
//	user, ok := c.GetAs[*models.User]("user")
func (c *Ctx) GetAs[T any](key string) (T, bool) {
	value, ok := c.Get(key).(T)
	return value, ok
}

// SessionAs returns the session value under key as a T, and false when there
// is none, it is something else, or the application has no session.
//
//	cartID, ok := c.SessionAs[int64]("cart_id")
func (c *Ctx) SessionAs[T any](key string) (T, bool) {
	sess, ok := c.session()
	if !ok {
		var zero T
		return zero, false
	}
	return sess.GetAs[T](c.RequestContext(), key)
}

// PopSessionAs is SessionAs that also removes the value, as a flash message
// is read once. The value is removed whatever its type, so a wrong T reports
// false and leaves nothing behind for the next request either.
//
//	notice, ok := c.PopSessionAs[string]("notice")
func (c *Ctx) PopSessionAs[T any](key string) (T, bool) {
	sess, ok := c.session()
	if !ok {
		var zero T
		return zero, false
	}
	return sess.PopAs[T](c.RequestContext(), key)
}

// session returns the application's session, logging when there is none as
// the untyped session accessors do.
func (c *Ctx) session() (*session.Session, bool) {
	sess, ok := c.Services().Lookup[*session.Session]()
	if !ok || sess == nil {
		slog.Error("session not set")
		return nil, false
	}
	return sess, true
}

// Validate parses the request into a T, validates it and returns it. It is
// c.Inputs().Validate[T]() in one call; see InputBinder.Validate for what T
// must implement. A validation failure is returned as it is, so a handler
// returning it answers 422, or redirects back with the errors.
//
//	in, err := c.Validate[inputs.PostInput]()
func (c *Ctx) Validate[T any]() (T, error) {
	return c.Inputs().Validate[T]()
}

// Memo is app.Memo on this request: what load returned the first time key was
// asked for during the request, calling load only then.
//
//	settings, err := c.Memo[*Settings]("tenant:settings", loadSettings)
func (c *Ctx) Memo[T any](key string, load func() (T, error)) (T, error) {
	return MemoContext(c.RequestContext(), key, load)
}

// ParamValue is what ParamAs and QueryAs parse into: a string, a boolean, an
// integer of any size or a float, or a type defined on one, such as
// `type Status string`. A type outside it does not compile; one implementing
// encoding.TextUnmarshaler is read with ParamText and QueryText instead.
type ParamValue interface {
	~string | ~bool |
		~int | ~int8 | ~int16 | ~int32 | ~int64 |
		~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 |
		~float32 | ~float64
}

// TextValue is the constraint ParamText and QueryText put on T: its pointer
// implements encoding.TextUnmarshaler, as uuid.UUID, time.Time and
// netip.Addr do. The second type parameter is inferred and never written.
type TextValue[T any] interface {
	*T
	encoding.TextUnmarshaler
}

// ErrMissingParam is wrapped by the ParamError that ParamAs, QueryAs,
// ParamText and QueryText return for a value that is absent or empty. For a
// query parameter with a default, QueryOr and QueryTextOr say so in one call.
var ErrMissingParam = errors.New("missing")

// ParamError is a path or query parameter that is missing or cannot be read
// as the type asked for. It answers 400 when a handler returns it, with
// Error() as the message, like any HttpError; register a *ParamError in the
// application's error map to answer it differently.
//
// The message names the parameter but not the value sent, which is in Value.
type ParamError struct {
	In    string // "path" or "query"
	Key   string
	Value string
	// Err is ErrMissingParam, or why Value could not be read: a
	// *strconv.NumError, or the type's UnmarshalText error.
	Err error

	want string
}

func (e *ParamError) Error() string {
	if errors.Is(e.Err, ErrMissingParam) {
		return fmt.Sprintf("%s parameter %q is required", e.In, e.Key)
	}
	var num *strconv.NumError
	if errors.As(e.Err, &num) && errors.Is(num.Err, strconv.ErrRange) {
		return fmt.Sprintf("%s parameter %q is out of range", e.In, e.Key)
	}
	return fmt.Sprintf("%s parameter %q must be %s", e.In, e.Key, e.want)
}

func (e *ParamError) Unwrap() error { return e.Err }

// GetHttpMessage makes a ParamError an HttpError answering 400.
func (e *ParamError) GetHttpMessage() HttpMessage {
	return HttpMessage{Status: http.StatusBadRequest, Message: e.Error()}
}

// ParamAs reads the path parameter key as a T. A value that is empty or
// cannot be read as T is a *ParamError, which answers 400 when returned.
//
//	id, err := c.ParamAs[int64]("id")
//
// Integers are decimal; a boolean is anything strconv.ParseBool reads, or
// "on" and "off" as a checkbox sends them; a float is finite. A T whose
// pointer implements encoding.TextUnmarshaler is read with it, so a
// `type Role int` that unmarshals "admin" is read as "admin".
func (c *Ctx) ParamAs[T ParamValue](key string) (T, error) {
	return parseParam[T]("path", key, c.Param(key))
}

// QueryAs reads the query parameter key as a T, as ParamAs reads a path
// parameter. An absent or empty one is an error wrapping ErrMissingParam,
// with T's zero value, so `n, _ := c.QueryAs[int]("limit")` is zero for
// both a missing and a malformed limit.
//
//	page, err := c.QueryAs[int]("page")
func (c *Ctx) QueryAs[T ParamValue](key string) (T, error) {
	return parseParam[T]("query", key, c.Query(key))
}

// QueryOr is QueryAs with a default: an absent or empty query parameter is
// fallback and no error. A value that is there but cannot be read as T is
// still the *ParamError QueryAs returns, answering 400 — ?limit=abc is a
// mistake to report, not a request for the default.
//
//	limit, err := c.QueryOr[int]("limit", 20)
//
// There is no ParamOr: a route that matched has every parameter its pattern
// names.
func (c *Ctx) QueryOr[T ParamValue](key string, fallback T) (T, error) {
	raw := c.Query(key)
	if raw == "" {
		return fallback, nil
	}
	return parseParam[T]("query", key, raw)
}

// Page is the ?page query parameter as a 1-based page number, for
// orm.Query's Paginate and SimplePaginate:
//
//	posts, err := orm.Model[models.Post]().Latest().Paginate(c, c.Page(), 15)
//
// An absent, malformed, zero or negative page is page 1 rather than an
// error — a pager link someone edited by hand is not worth a 400 — and one
// past math.MaxInt32 is math.MaxInt32, so the offset a page becomes cannot
// overflow. Use QueryOr for a parameter of another name, or to answer 400 to
// a malformed one.
func (c *Ctx) Page() int {
	page, err := strconv.Atoi(c.Query("page"))
	switch {
	case errors.Is(err, strconv.ErrRange) && page > 0, page > math.MaxInt32:
		// Atoi reports a number too large for an int as the largest one.
		return math.MaxInt32
	case err != nil || page < 1:
		return 1
	}
	return page
}

// ParamText reads the path parameter key into a T through its
// UnmarshalText, as flag.TextVar reads a flag: a UUID, a time.Time, a
// netip.Addr. Its errors are ParamAs's.
//
//	id, err := c.ParamText[uuid.UUID]("id")
func (c *Ctx) ParamText[T any, P TextValue[T]](key string) (T, error) {
	return parseText[T, P]("path", key, c.Param(key))
}

// QueryText reads the query parameter key into a T through its
// UnmarshalText. Its errors are QueryAs's.
//
//	since, err := c.QueryText[time.Time]("since")
func (c *Ctx) QueryText[T any, P TextValue[T]](key string) (T, error) {
	return parseText[T, P]("query", key, c.Query(key))
}

// QueryTextOr is QueryText with a default, as QueryOr is QueryAs with one.
//
//	since, err := c.QueryTextOr[time.Time]("since", time.Now().AddDate(0, 0, -30))
func (c *Ctx) QueryTextOr[T any, P TextValue[T]](key string, fallback T) (T, error) {
	raw := c.Query(key)
	if raw == "" {
		return fallback, nil
	}
	return parseText[T, P]("query", key, raw)
}

func parseText[T any, P TextValue[T]](in, key, raw string) (T, error) {
	var value T
	if raw == "" {
		return value, &ParamError{In: in, Key: key, Err: ErrMissingParam}
	}
	if err := P(&value).UnmarshalText([]byte(raw)); err != nil {
		var zero T
		return zero, &ParamError{In: in, Key: key, Value: raw, Err: err, want: "a valid " + reflect.TypeFor[T]().String()}
	}
	return value, nil
}

func parseParam[T ParamValue](in, key, raw string) (T, error) {
	var value T
	if raw == "" {
		return value, &ParamError{In: in, Key: key, Err: ErrMissingParam}
	}
	fail := func(err error, want string) (T, error) {
		var zero T
		return zero, &ParamError{In: in, Key: key, Value: raw, Err: err, want: want}
	}

	// A type that says how it reads itself is read that way.
	if u, ok := any(&value).(encoding.TextUnmarshaler); ok {
		if err := u.UnmarshalText([]byte(raw)); err != nil {
			return fail(err, "a valid "+reflect.TypeFor[T]().String())
		}
		return value, nil
	}

	// The built-in types without reflection, which is every call that does
	// not name a type of its own.
	switch p := any(&value).(type) {
	case *string:
		*p = raw
		return value, nil
	case *int:
		n, err := strconv.ParseInt(raw, 10, strconv.IntSize)
		if err != nil {
			return fail(err, "an integer")
		}
		*p = int(n)
		return value, nil
	case *int64:
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return fail(err, "an integer")
		}
		*p = n
		return value, nil
	case *uint64:
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return fail(err, "a non-negative integer")
		}
		*p = n
		return value, nil
	case *bool:
		b, err := parseBool(raw)
		if err != nil {
			return fail(err, "true or false")
		}
		*p = b
		return value, nil
	}

	v := reflect.ValueOf(&value).Elem()
	switch v.Kind() {
	case reflect.String:
		v.SetString(raw)
	case reflect.Bool:
		b, err := parseBool(raw)
		if err != nil {
			return fail(err, "true or false")
		}
		v.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, v.Type().Bits())
		if err != nil {
			return fail(err, "an integer")
		}
		v.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(raw, 10, v.Type().Bits())
		if err != nil {
			return fail(err, "a non-negative integer")
		}
		v.SetUint(n)
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(raw, v.Type().Bits())
		if err == nil && (math.IsNaN(f) || math.IsInf(f, 0)) {
			err = &strconv.NumError{Func: "ParseFloat", Num: raw, Err: strconv.ErrSyntax}
		}
		if err != nil {
			return fail(err, "a number")
		}
		v.SetFloat(f)
	}
	return value, nil
}

// parseBool is strconv.ParseBool, plus the "on" a checkbox without a value
// sends and its "off".
func parseBool(raw string) (bool, error) {
	switch raw {
	case "on":
		return true, nil
	case "off":
		return false, nil
	}
	return strconv.ParseBool(raw)
}
