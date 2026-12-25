package app

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/orm"
)

func serveNotFoundRoute(t *testing.T, a *application, handler Handler, accept string) *httptest.ResponseRecorder {
	t.Helper()
	route := &Route{Method: http.MethodGet, Path: "/post", Handlers: []Handler{handler}, router: a.router}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/post", nil)
	if accept != "" {
		r.Header.Set("Accept", accept)
	}
	serveErrorRoute(a, route, w, r)
	return w
}

// A record that does not exist is a 404, whether the handler returns the
// ORM's error as it is or wrapped, and in whichever shape the client asked
// for. It was a 500 with the error logged as a failure.
func TestARecordNotFoundIsA404(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"as it is", orm.ErrNotFound},
		{"wrapped", fmt.Errorf("loading post 7: %w", orm.ErrNotFound)},
		{"wrapped twice", fmt.Errorf("show: %w", fmt.Errorf("repo: %w", orm.ErrNotFound))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testErrorHandlerApp(t, true)
			handler := func(Context) error { return tc.err }

			json := serveNotFoundRoute(t, a, handler, "application/json")
			if json.Code != http.StatusNotFound || json.Body.String() != `{"message":"Not Found"}` {
				t.Fatalf("JSON: status=%d body=%s", json.Code, json.Body.String())
			}
			html := serveNotFoundRoute(t, a, handler, "text/html")
			if html.Code != http.StatusNotFound || html.Body.String() != "Not Found" {
				t.Fatalf("HTML: status=%d body=%s", html.Code, html.Body.String())
			}
		})
	}
}

// With an error map, the application's own 404 handler answers it — the one
// the scaffold registers, which renders the error page, the JSON body or the
// Inertia redirect — and finds a 404 HttpError under "error".
func TestARecordNotFoundReachesTheErrorMapsNotFoundHandler(t *testing.T) {
	a := testErrorHandlerApp(t, true)
	var seen any
	a.errMap = ErrMap{
		ErrNotFound: func(c Context) error {
			seen = c.Get("error")
			return c.SetStatus(http.StatusNotFound).JSON(M{"page": "404"})
		},
		ErrInternalServerError: func(c Context) error {
			return c.SetStatus(http.StatusInternalServerError).JSON(M{"page": "500"})
		},
	}
	w := serveNotFoundRoute(t, a, func(Context) error { return fmt.Errorf("show: %w", orm.ErrNotFound) }, "application/json")
	if w.Code != http.StatusNotFound || w.Body.String() != `{"page":"404"}` {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var httpErr HttpError
	if err, ok := seen.(error); !ok || !errors.As(err, &httpErr) || httpErr.GetHttpMessage().Status != http.StatusNotFound {
		t.Fatalf("the handler found %#v under \"error\"", seen)
	}
}

// An error that already carries a status keeps it, and an error that is not
// about a missing record is still a 500.
func TestOnlyANotFoundErrorBecomesA404(t *testing.T) {
	a := testErrorHandlerApp(t, true)
	forbidden := func(Context) error {
		return &ForbiddenError{HttpMessage{http.StatusForbidden, fmt.Sprintf("forbidden: %v", orm.ErrNotFound)}}
	}
	if w := serveNotFoundRoute(t, a, forbidden, "application/json"); w.Code != http.StatusForbidden {
		t.Fatalf("a 403 became %d", w.Code)
	}
	wrapsBoth := func(Context) error { return fmt.Errorf("%w: %w", ErrForbidden, orm.ErrNotFound) }
	if w := serveNotFoundRoute(t, a, wrapsBoth, "application/json"); w.Code != http.StatusForbidden {
		t.Fatalf("an error carrying 403 and wrapping a not-found became %d", w.Code)
	}
	if w := serveNotFoundRoute(t, a, func(Context) error { return orm.ErrNoRowsAffected }, "application/json"); w.Code != http.StatusInternalServerError {
		t.Fatalf("another ORM error became %d", w.Code)
	}
}
