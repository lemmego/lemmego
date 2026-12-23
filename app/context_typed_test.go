package app

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2"
	"lemmego.org/session"
	"lemmego.org/shared"
)

func TestGetAsReadsTypedRequestValues(t *testing.T) {
	c := NewContext(nil, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	type user struct{ Name string }
	c.Set("user", &user{Name: "Ada"})
	c.Set("count", 3)

	if got, ok := c.GetAs[*user]("user"); !ok || got.Name != "Ada" {
		t.Fatalf("GetAs[*user] = %v, %v", got, ok)
	}
	if got, ok := c.GetAs[int]("count"); !ok || got != 3 {
		t.Fatalf("GetAs[int] = %v, %v", got, ok)
	}
	if got, ok := c.GetAs[int]("absent"); ok || got != 0 {
		t.Fatalf("GetAs on a missing key = %v, %v; want zero, false", got, ok)
	}
	// The wrong type is false, not a panic as c.Get(key).(T) would be.
	if got, ok := c.GetAs[string]("count"); ok || got != "" {
		t.Fatalf("GetAs[string] on an int = %q, %v; want zero, false", got, ok)
	}
	if got, ok := c.GetAs[*user]("count"); ok || got != nil {
		t.Fatalf("GetAs[*user] on an int = %v, %v; want nil, false", got, ok)
	}
}

// sessionApp boots an application with a session and serves one route on it.
func sessionApp(t *testing.T, handler Handler) http.Handler {
	t.Helper()
	a := Configure().(*application)
	manager := scs.New()
	registerTestService(t, a, session.New(manager.Store, manager.Cookie))
	a.Router().Get("/s", handler)
	return a.serveHandler()
}

func TestSessionAsAndPopSessionAsReadTypedSessionValues(t *testing.T) {
	var failures []string
	fail := func(format string, args ...any) { failures = append(failures, fmt.Sprintf(format, args...)) }

	handler := sessionApp(t, func(c Context) error {
		c.PutSession("cart_id", int64(42))
		c.PutSession("notice", "saved")
		c.PutSession("number", 7)

		if got, ok := c.SessionAs[int64]("cart_id"); !ok || got != 42 {
			fail("SessionAs[int64] = %v, %v", got, ok)
		}
		if got, ok := c.SessionAs[string]("absent"); ok || got != "" {
			fail("SessionAs on a missing key = %q, %v", got, ok)
		}
		if got, ok := c.SessionAs[string]("cart_id"); ok || got != "" {
			fail("SessionAs[string] on an int64 = %q, %v; want zero, false", got, ok)
		}
		// SessionAs leaves the value where it was.
		if _, ok := c.SessionAs[int64]("cart_id"); !ok {
			fail("SessionAs removed the value")
		}

		if got, ok := c.PopSessionAs[string]("notice"); !ok || got != "saved" {
			fail("PopSessionAs[string] = %q, %v", got, ok)
		}
		if got, ok := c.PopSessionAs[string]("notice"); ok || got != "" {
			fail("a second PopSessionAs = %q, %v; want it gone", got, ok)
		}
		// A wrong type is false, and the value is popped all the same.
		if got, ok := c.PopSessionAs[string]("number"); ok || got != "" {
			fail("PopSessionAs[string] on an int = %q, %v; want zero, false", got, ok)
		}
		if c.Session("number") != nil {
			fail("PopSessionAs with the wrong type left the value behind")
		}
		return c.NoContent()
	})
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/s", nil))
	for _, f := range failures {
		t.Error(f)
	}
}

func TestTypedSessionReadsWithoutASession(t *testing.T) {
	c := NewContext(Configure(), httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if got, ok := c.SessionAs[string]("k"); ok || got != "" {
		t.Fatalf("SessionAs without a session = %q, %v", got, ok)
	}
	if got, ok := c.PopSessionAs[int]("k"); ok || got != 0 {
		t.Fatalf("PopSessionAs without a session = %v, %v", got, ok)
	}
	c = NewContext(nil, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if _, ok := c.SessionAs[string]("k"); ok {
		t.Fatal("SessionAs without an application reported a value")
	}
}

type paramStatus string

type paramLevel uint8

// paramRole is an integer that reads itself from a name.
type paramRole int

func (r *paramRole) UnmarshalText(text []byte) error {
	switch string(text) {
	case "admin":
		*r = 1
	case "member":
		*r = 2
	default:
		return errors.New("unknown role")
	}
	return nil
}

func queryContext(query string) Context {
	return NewContext(nil, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/?"+query, nil))
}

func TestQueryAsParsesEachSupportedType(t *testing.T) {
	c := queryContext("s=go&i=-12&i8=127&i64=9000000000&u=7&u16=65535&u64=18446744073709551615&f=2.5&f32=0.25" +
		"&b=true&on=on&off=off&one=1&status=open&level=3&role=admin")

	check := func(name string, got, want any, err error) {
		t.Helper()
		if err != nil || got != want {
			t.Errorf("%s = %v (%T), %v; want %v (%T)", name, got, got, err, want, want)
		}
	}
	s, err := c.QueryAs[string]("s")
	check("string", s, "go", err)
	i, err := c.QueryAs[int]("i")
	check("int", i, -12, err)
	i8, err := c.QueryAs[int8]("i8")
	check("int8", i8, int8(127), err)
	i64, err := c.QueryAs[int64]("i64")
	check("int64", i64, int64(9000000000), err)
	u, err := c.QueryAs[uint]("u")
	check("uint", u, uint(7), err)
	u16, err := c.QueryAs[uint16]("u16")
	check("uint16", u16, uint16(65535), err)
	u64, err := c.QueryAs[uint64]("u64")
	check("uint64", u64, uint64(18446744073709551615), err)
	f, err := c.QueryAs[float64]("f")
	check("float64", f, 2.5, err)
	f32, err := c.QueryAs[float32]("f32")
	check("float32", f32, float32(0.25), err)
	b, err := c.QueryAs[bool]("b")
	check("bool", b, true, err)
	on, err := c.QueryAs[bool]("on")
	check("bool on", on, true, err)
	off, err := c.QueryAs[bool]("off")
	check("bool off", off, false, err)
	one, err := c.QueryAs[bool]("one")
	check("bool 1", one, true, err)
	status, err := c.QueryAs[paramStatus]("status")
	check("named string", status, paramStatus("open"), err)
	level, err := c.QueryAs[paramLevel]("level")
	check("named uint8", level, paramLevel(3), err)
	role, err := c.QueryAs[paramRole]("role")
	check("TextUnmarshaler int", role, paramRole(1), err)
}

func TestQueryAsReportsMissingAndMalformedValues(t *testing.T) {
	c := queryContext("empty=&word=abc&big=128&neg=-1&nan=NaN&inf=Inf&hex=0x10&maybe=sure&level=256&role=owner")

	type outcome struct {
		err     error
		message string
		missing bool
	}
	cases := map[string]func() outcome{
		"absent int": func() outcome {
			v, err := c.QueryAs[int]("absent")
			if v != 0 {
				t.Errorf("absent: value %d, want zero", v)
			}
			return outcome{err, `query parameter "absent" is required`, true}
		},
		"empty string": func() outcome {
			_, err := c.QueryAs[string]("empty")
			return outcome{err, `query parameter "empty" is required`, true}
		},
		"word as int": func() outcome {
			v, err := c.QueryAs[int]("word")
			if v != 0 {
				t.Errorf("word: value %d, want zero", v)
			}
			return outcome{err, `query parameter "word" must be an integer`, false}
		},
		"hex as int": func() outcome {
			_, err := c.QueryAs[int64]("hex")
			return outcome{err, `query parameter "hex" must be an integer`, false}
		},
		"overflow int8": func() outcome {
			v, err := c.QueryAs[int8]("big")
			if v != 0 {
				t.Errorf("big: value %d, want zero rather than the clamped maximum", v)
			}
			return outcome{err, `query parameter "big" is out of range`, false}
		},
		"negative uint": func() outcome {
			_, err := c.QueryAs[uint64]("neg")
			return outcome{err, `query parameter "neg" must be a non-negative integer`, false}
		},
		"overflow named uint8": func() outcome {
			_, err := c.QueryAs[paramLevel]("level")
			return outcome{err, `query parameter "level" is out of range`, false}
		},
		"NaN": func() outcome {
			_, err := c.QueryAs[float64]("nan")
			return outcome{err, `query parameter "nan" must be a number`, false}
		},
		"Inf": func() outcome {
			_, err := c.QueryAs[float32]("inf")
			return outcome{err, `query parameter "inf" must be a number`, false}
		},
		"bool": func() outcome {
			_, err := c.QueryAs[bool]("maybe")
			return outcome{err, `query parameter "maybe" must be true or false`, false}
		},
		"TextUnmarshaler": func() outcome {
			_, err := c.QueryAs[paramRole]("role")
			return outcome{err, `query parameter "role" must be a valid app.paramRole`, false}
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			got := run()
			var perr *ParamError
			if !errors.As(got.err, &perr) {
				t.Fatalf("err = %v (%T), want a *ParamError", got.err, got.err)
			}
			if perr.Error() != got.message {
				t.Errorf("message = %q, want %q", perr.Error(), got.message)
			}
			if perr.In != "query" {
				t.Errorf("In = %q, want query", perr.In)
			}
			if errors.Is(got.err, ErrMissingParam) != got.missing {
				t.Errorf("errors.Is(err, ErrMissingParam) = %v, want %v", !got.missing, got.missing)
			}
			if status := perr.GetHttpMessage().Status; status != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", status)
			}
		})
	}

	// The parse error underneath is reachable, and the value sent is kept
	// out of the message but on the error.
	_, err := c.QueryAs[int]("word")
	var num *strconv.NumError
	var perr *ParamError
	if !errors.As(err, &num) || !errors.As(err, &perr) || perr.Value != "abc" || strings.Contains(err.Error(), "abc") {
		t.Fatalf("err = %v; want a *strconv.NumError underneath and Value abc kept out of the message", err)
	}
}

func TestParamAsAndParamTextReadPathParameters(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.SetPathValue("id", "42")
	r.SetPathValue("addr", "10.0.0.1")
	r.SetPathValue("bad", "x")
	c := NewContext(nil, httptest.NewRecorder(), r)

	if id, err := c.ParamAs[int64]("id"); err != nil || id != 42 {
		t.Fatalf("ParamAs[int64] = %v, %v", id, err)
	}
	if addr, err := c.ParamText[netip.Addr]("addr"); err != nil || addr != netip.MustParseAddr("10.0.0.1") {
		t.Fatalf("ParamText[netip.Addr] = %v, %v", addr, err)
	}
	var perr *ParamError
	if _, err := c.ParamAs[int]("bad"); !errors.As(err, &perr) || perr.In != "path" || err.Error() != `path parameter "bad" must be an integer` {
		t.Fatalf("ParamAs on a word = %v", err)
	}
	if v, err := c.ParamText[netip.Addr]("bad"); !errors.As(err, &perr) || v.IsValid() || err.Error() != `path parameter "bad" must be a valid netip.Addr` {
		t.Fatalf("ParamText on a word = %v, %v", v, err)
	}
	if _, err := c.ParamText[netip.Addr]("absent"); !errors.Is(err, ErrMissingParam) || err.Error() != `path parameter "absent" is required` {
		t.Fatalf("ParamText on a missing parameter = %v", err)
	}
}

func TestQueryTextReadsATextUnmarshaler(t *testing.T) {
	c := queryContext("since=2026-12-01T10:00:00Z&bad=yesterday")
	since, err := c.QueryText[time.Time]("since")
	if err != nil || !since.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("QueryText[time.Time] = %v, %v", since, err)
	}
	if _, err := c.QueryText[time.Time]("bad"); err == nil || err.Error() != `query parameter "bad" must be a valid time.Time` {
		t.Fatalf("QueryText on a malformed time = %v", err)
	}
	if _, err := c.QueryText[time.Time]("absent"); !errors.Is(err, ErrMissingParam) {
		t.Fatalf("QueryText on a missing key = %v", err)
	}
}

// What a client receives when a handler returns the error: a 400 with the
// message, in the shape it asked for, in production too — unlike an
// unrecognised error, whose text is hidden there.
func TestAParamErrorAnswers400ThroughARoute(t *testing.T) {
	a := testErrorHandlerApp(t, true)
	a.Router().Get("/items/{id}", func(c Context) error {
		id, err := c.ParamAs[int]("id")
		if err != nil {
			return err
		}
		page, err := c.QueryAs[int]("page")
		if err != nil {
			return err
		}
		return c.JSON(M{"id": id, "page": page})
	})
	handler := a.serveHandler()
	serve := func(path, accept string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Accept", accept)
		handler.ServeHTTP(w, r)
		return w
	}

	for _, tc := range []struct {
		path, accept string
		status       int
		body         string
	}{
		{"/items/7?page=2", "application/json", 200, `{"id":7,"page":2}`},
		{"/items/abc?page=2", "application/json", 400, `{"message":"path parameter \"id\" must be an integer"}`},
		{"/items/7", "application/json", 400, `{"message":"query parameter \"page\" is required"}`},
		{"/items/7?page=x", "text/html", 400, `query parameter "page" must be an integer`},
	} {
		w := serve(tc.path, tc.accept)
		if w.Code != tc.status || strings.TrimSpace(w.Body.String()) != tc.body {
			t.Errorf("%s (%s): %d %s; want %d %s", tc.path, tc.accept, w.Code, w.Body.String(), tc.status, tc.body)
		}
	}
}

// An application can answer a *ParamError its own way through its error map.
func TestTheErrorMapCanAnswerAParamError(t *testing.T) {
	a := testErrorHandlerApp(t, false)
	a.errMap = ErrMap{&ParamError{}: func(c Context) error {
		perr, _ := c.GetAs[*ParamError]("error")
		return c.SetStatus(http.StatusNotFound).JSON(M{"missing": perr.Key})
	}}
	a.Router().Get("/items/{id}", func(c Context) error {
		_, err := c.ParamAs[int]("id")
		return err
	})
	w := httptest.NewRecorder()
	a.serveHandler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/items/abc", nil))
	if w.Code != http.StatusNotFound || strings.TrimSpace(w.Body.String()) != `{"missing":"id"}` {
		t.Fatalf("error map: %d %s", w.Code, w.Body.String())
	}
}

type typedValidatedInput struct {
	Name string `json:"name" form:"name"`
}

func (in *typedValidatedInput) Validate(c Context) error {
	if in.Name == "" {
		return shared.ValidationErrors{"name": {"The name is required."}}
	}
	return nil
}

type typedPlainInput struct {
	Name string `json:"name" form:"name"`
}

func jsonContext(body string) Context {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return NewContext(nil, httptest.NewRecorder(), r)
}

func TestValidateBindsAndValidates(t *testing.T) {
	if in, err := jsonContext(`{"name":"Ada"}`).Validate[typedValidatedInput](); err != nil || in.Name != "Ada" {
		t.Fatalf("Validate = %+v, %v", in, err)
	}
	var verrs shared.ValidationErrors
	if _, err := jsonContext(`{"name":""}`).Validate[typedValidatedInput](); !errors.As(err, &verrs) || len(verrs["name"]) != 1 {
		t.Fatalf("Validate on an invalid input = %v, want its ValidationErrors", err)
	}
	if _, err := jsonContext(`{"name":"Ada"}`).Validate[typedPlainInput](); err == nil || !strings.Contains(err.Error(), "must implement RequestInputValidator") {
		t.Fatalf("Validate on a type that cannot validate = %v", err)
	}
	if _, err := jsonContext(`{`).Validate[typedValidatedInput](); err == nil {
		t.Fatal("Validate on a malformed body returned no error")
	}
}

// A failed Validate answers through the route as any validation error does.
func TestValidateAnswers422ThroughARoute(t *testing.T) {
	a := testErrorHandlerApp(t, false)
	a.Router().Post("/people", func(c Context) error {
		in, err := c.Validate[typedValidatedInput]()
		if err != nil {
			return err
		}
		return c.JSON(M{"name": in.Name})
	})
	handler := a.serveHandler()
	for body, want := range map[string]int{`{"name":"Ada"}`: 200, `{"name":""}`: 422, `{`: 400} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/people", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json")
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s: %d %s; want %d", body, w.Code, w.Body.String(), want)
		}
	}
}

func TestMemoMethodLoadsOncePerRequest(t *testing.T) {
	loads := 0
	var got []string
	handler := sessionApp(t, func(c Context) error {
		for range 3 {
			v, err := c.Memo[string]("settings", func() (string, error) { loads++; return "loaded", nil })
			if err != nil {
				return err
			}
			got = append(got, v)
		}
		return c.NoContent()
	})
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/s", nil))
	if loads != 1 || len(got) != 3 || got[2] != "loaded" {
		t.Fatalf("loads = %d, got %v; want one load read three times", loads, got)
	}
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/s", nil))
	if loads != 2 {
		t.Fatalf("a second request made %d loads in all, want its own", loads)
	}
}

func TestQueryOrFallsBackOnlyWhenTheValueIsAbsent(t *testing.T) {
	c := queryContext("limit=50&empty=&bad=abc&status=open&since=2026-12-01T10:00:00Z&late=yesterday")

	if got, err := c.QueryOr[int]("limit", 20); err != nil || got != 50 {
		t.Errorf("present: %d, %v; want 50", got, err)
	}
	if got, err := c.QueryOr[int]("absent", 20); err != nil || got != 20 {
		t.Errorf("absent: %d, %v; want the fallback 20 and no error", got, err)
	}
	if got, err := c.QueryOr[int]("empty", 20); err != nil || got != 20 {
		t.Errorf("empty: %d, %v; want the fallback 20 and no error", got, err)
	}
	if got, err := c.QueryOr[paramStatus]("status", "closed"); err != nil || got != "open" {
		t.Errorf("named string: %q, %v", got, err)
	}
	// Malformed is not absent: the same 400 QueryAs gives, and zero rather
	// than the fallback, so nothing is served on a value nobody asked for.
	got, err := c.QueryOr[int]("bad", 20)
	var perr *ParamError
	if !errors.As(err, &perr) || got != 0 || errors.Is(err, ErrMissingParam) ||
		err.Error() != `query parameter "bad" must be an integer` || perr.GetHttpMessage().Status != http.StatusBadRequest {
		t.Errorf("malformed: %d, %v; want zero and the 400 ParamError", got, err)
	}

	fallback := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if got, err := c.QueryTextOr[time.Time]("since", fallback); err != nil || !got.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("QueryTextOr present: %v, %v", got, err)
	}
	if got, err := c.QueryTextOr[time.Time]("absent", fallback); err != nil || !got.Equal(fallback) {
		t.Errorf("QueryTextOr absent: %v, %v; want the fallback", got, err)
	}
	if _, err := c.QueryTextOr[time.Time]("late", fallback); !errors.As(err, &perr) || err.Error() != `query parameter "late" must be a valid time.Time` {
		t.Errorf("QueryTextOr malformed: %v", err)
	}
}

func TestQueryOrThroughARoute(t *testing.T) {
	a := testErrorHandlerApp(t, false)
	a.Router().Get("/feedback", func(c Context) error {
		limit, err := c.QueryOr[int]("limit", 20)
		if err != nil {
			return err
		}
		return c.JSON(M{"limit": limit})
	})
	handler := a.serveHandler()
	for path, want := range map[string]string{
		"/feedback":           `200 {"limit":20}`,
		"/feedback?limit=":    `200 {"limit":20}`,
		"/feedback?limit=5":   `200 {"limit":5}`,
		"/feedback?limit=all": `400 {"message":"query parameter \"limit\" must be an integer"}`,
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Accept", "application/json")
		handler.ServeHTTP(w, r)
		if got := fmt.Sprintf("%d %s", w.Code, strings.TrimSpace(w.Body.String())); got != want {
			t.Errorf("%s: %s; want %s", path, got, want)
		}
	}
}
