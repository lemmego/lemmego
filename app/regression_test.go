package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alexedwards/scs/v2"
	"lemmego.org/session"
)

type regressionProvider struct{}

func (regressionProvider) Provide(*ProviderContext) error { return nil }

func TestConfigureRetainsProvidersAndErrMap(t *testing.T) {
	provider := regressionProvider{}
	errMap := ErrMap{ErrNotFound: func(Context) error { return nil }}

	configured := Configure(WithProviders([]Provider{provider}), WithErrMap(errMap)).(*application)

	if len(configured.providers) != 1 || configured.providers[0] != provider {
		t.Fatalf("expected configured provider to be retained")
	}
	if len(configured.errMap) != 1 || configured.errMap[ErrNotFound] == nil {
		t.Fatalf("expected configured error map to be retained")
	}
}

func TestConfigureUsesIsolatedConfiguration(t *testing.T) {
	first := Configure(WithEnv(map[string]string{"APP_NAME": "first"}))
	second := Configure(WithEnv(map[string]string{"APP_NAME": "second"}))

	if first.Config().Name != "first" {
		t.Fatalf("first application configuration was overwritten: %v", first.Config().Name)
	}
	if second.Config().Name != "second" {
		t.Fatalf("second application configuration was overwritten: %v", second.Config().Name)
	}
}

func TestErrorJSONUsesRequestedStatus(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("Accept", "application/json")
	writer := httptest.NewRecorder()
	ctx := &Ctx{request: request, writer: writer}

	if err := ctx.Error(http.StatusTeapot, errors.New("short and stout")); err != nil {
		t.Fatal(err)
	}
	if writer.Code != http.StatusTeapot {
		t.Fatalf("expected %d, got %d", http.StatusTeapot, writer.Code)
	}
}

func testErrorHandlerApp(t *testing.T, production bool) *application {
	t.Helper()
	if production {
		t.Setenv("APP_ENV", "production")
	} else {
		t.Setenv("APP_ENV", "development")
	}

	a := Configure().(*application)
	manager := scs.New()
	registerTestService(t, a, session.New(manager.Store, manager.Cookie))
	return a
}

func serveErrorRoute(a *application, route *Route, w http.ResponseWriter, r *http.Request) {
	Get[*session.Session](a).LoadAndSave(http.HandlerFunc(makeHandlerFunc(a, route))).ServeHTTP(w, r)
}

func TestUnhandledErrorHidesDetailsInProductionJSON(t *testing.T) {
	a := testErrorHandlerApp(t, true)
	route := &Route{
		Method:   http.MethodGet,
		Path:     "/failure",
		Handlers: []Handler{func(Context) error { return errors.New("database password leaked") }},
		router:   a.router,
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/failure", nil)
	r.Header.Set("Accept", "application/json")
	serveErrorRoute(a, route, w, r)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
	if got := w.Body.String(); got != `{"message":"Internal Server Error"}` {
		t.Fatalf("unexpected response: %s", got)
	}
}

func TestUnhandledErrorHidesDetailsInProductionHTML(t *testing.T) {
	a := testErrorHandlerApp(t, true)
	route := &Route{
		Method:   http.MethodGet,
		Path:     "/failure",
		Handlers: []Handler{func(Context) error { return errors.New("database password leaked") }},
		router:   a.router,
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/failure", nil)
	r.Header.Set("Accept", "text/html")
	serveErrorRoute(a, route, w, r)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
	if got := w.Body.String(); got != "Internal Server Error" {
		t.Fatalf("unexpected response: %s", got)
	}
}

func TestUnhandledErrorRetainsDetailsInDevelopment(t *testing.T) {
	a := testErrorHandlerApp(t, false)
	route := &Route{
		Method:   http.MethodGet,
		Path:     "/failure",
		Handlers: []Handler{func(Context) error { return errors.New("useful development detail") }},
		router:   a.router,
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/failure", nil)
	r.Header.Set("Accept", "application/json")
	serveErrorRoute(a, route, w, r)

	if !strings.Contains(w.Body.String(), "useful development detail") {
		t.Fatalf("development response omitted error detail: %s", w.Body.String())
	}
}

func TestExplicitHttpErrorMessageRemainsPublicInProduction(t *testing.T) {
	a := testErrorHandlerApp(t, true)
	route := &Route{
		Method:   http.MethodGet,
		Path:     "/failure",
		Handlers: []Handler{func(Context) error { return &BadRequestError{HttpMessage{http.StatusBadRequest, "email is invalid"}} }},
		router:   a.router,
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/failure", nil)
	r.Header.Set("Accept", "application/json")
	serveErrorRoute(a, route, w, r)

	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "email is invalid") {
		t.Fatalf("explicit public error was not preserved: status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestDefaultErrorRouteIsRegisteredAndEscapesMessage(t *testing.T) {
	a := testErrorHandlerApp(t, false)
	if err := a.registerRoutes(); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodGet, "/error", nil)
	w := httptest.NewRecorder()
	Get[*session.Session](a).LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Get[*session.Session](a).Put(r.Context(), "error", "<script>alert(1)</script>")
		a.router.ServeHTTP(w, r)
	})).ServeHTTP(w, request)

	if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "<script>") {
		t.Fatalf("default error route was not safely rendered: status=%d body=%s", w.Code, w.Body.String())
	}
}

// recordingShutdown notes the order it was torn down in.
type recordingShutdown struct {
	name  string
	order *[]string
}

func (r *recordingShutdown) Provide(*ProviderContext) error { return nil }

func (r *recordingShutdown) Shutdown(context.Context) error {
	*r.order = append(*r.order, r.name)
	return nil
}

// TestProvidersShutDownInReverse.
//
// LoadProviders is ordered so a provider comes after whatever it borrows.
// Tearing down in the same order closes the borrowed thing first, so the
// borrower's Shutdown runs against a closed pool — invisible for a provider
// that frees only its own state, and lossy for one with anything to flush.
func TestProvidersShutDownInReverse(t *testing.T) {
	var order []string

	engine := Configure(WithProviders([]Provider{
		&recordingShutdown{name: "connector", order: &order},
		&recordingShutdown{name: "queue", order: &order},
		&recordingShutdown{name: "observe", order: &order},
	}))

	a, ok := engine.(*application)
	if !ok {
		t.Fatalf("Configure returned %T, want *application", engine)
	}
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	a.shutDown()

	want := []string{"observe", "queue", "connector"}
	if len(order) != len(want) {
		t.Fatalf("shut down %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("shut down %v, want %v — a provider that borrows the "+
				"connection is being torn down after the connector closed it",
				order, want)
		}
	}
}

// c.InternalServerError(err) and the other 5xx helpers carry the cause in their
// message ("server error: <cause>"). In production that message must not reach
// the client, any more than a plain returned error's does; outside production
// it still does, for the developer.
func TestServerErrorHelperHidesItsCauseInProduction(t *testing.T) {
	for _, accept := range []string{"application/json", "text/html"} {
		for _, production := range []bool{true, false} {
			a := testErrorHandlerApp(t, production)
			route := &Route{
				Method: http.MethodGet,
				Path:   "/failure",
				Handlers: []Handler{func(c Context) error {
					return c.InternalServerError(errors.New("database password leaked"))
				}},
				router: a.router,
			}
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/failure", nil)
			r.Header.Set("Accept", accept)
			serveErrorRoute(a, route, w, r)

			if w.Code != http.StatusInternalServerError {
				t.Fatalf("%s production=%v: expected 500, got %d", accept, production, w.Code)
			}
			leaked := strings.Contains(w.Body.String(), "database password leaked")
			if production && leaked {
				t.Errorf("%s in production: the cause reached the client: %s", accept, w.Body.String())
			}
			if !production && !leaked {
				t.Errorf("%s in development: the cause should be shown: %s", accept, w.Body.String())
			}
		}
	}
}
