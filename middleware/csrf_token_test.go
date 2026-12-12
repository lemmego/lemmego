package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
)

func csrfTestApp(routes func(r app.Router)) app.Bootstrapper {
	return app.Configure().WithConfig(config.M{"app": config.M{"name": "csrf-test", "env": "test"}}).
		WithMiddlewares([]app.Handler{VerifyCSRF(nil)}).
		WithRoutes([]app.RouteCallback{func(a app.App) { routes(a.Router()) }})
}

// Laravel's frontends send the token from <meta name="csrf-token"> as
// X-CSRF-TOKEN. A request carrying it in that header alone used to be read as
// carrying no token.
func TestTheTokenIsReadFromTheXCSRFTokenHeader(t *testing.T) {
	var got string
	a := csrfTestApp(func(r app.Router) {
		r.Get("/probe", func(c app.Context) error {
			got = getTokenFromRequest(c)
			return nil
		})
	})
	r := httptest.NewRequest(http.MethodGet, "/probe", nil)
	r.Header.Set("X-CSRF-TOKEN", "meta-token")
	a.Handler().ServeHTTP(httptest.NewRecorder(), r)
	if got != "meta-token" {
		t.Fatalf("token = %q, want the X-CSRF-TOKEN header's", got)
	}
}

// X-XSRF-TOKEN, the cookie's echo, still wins when both are sent.
func TestTheXSRFHeaderStillTakesPrecedence(t *testing.T) {
	var got string
	a := csrfTestApp(func(r app.Router) {
		r.Get("/probe", func(c app.Context) error {
			got = getTokenFromRequest(c)
			return nil
		})
	})
	r := httptest.NewRequest(http.MethodGet, "/probe", nil)
	r.Header.Set("X-XSRF-TOKEN", "cookie-token")
	r.Header.Set("X-CSRF-TOKEN", "meta-token")
	a.Handler().ServeHTTP(httptest.NewRecorder(), r)
	if got != "cookie-token" {
		t.Fatalf("token = %q, want the X-XSRF-TOKEN header's", got)
	}
}

// CSRFToken is the token VerifyCSRF issued for this request — the one in the
// cookie — so a page can embed it in a meta tag or a prop.
func TestCSRFTokenIsTheTokenTheMiddlewareIssued(t *testing.T) {
	var embedded string
	a := csrfTestApp(func(r app.Router) {
		r.Get("/page", func(c app.Context) error {
			embedded = CSRFToken(c)
			return nil
		})
	})
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/page", nil))

	var cookie string
	for _, c := range w.Result().Cookies() {
		if c.Name == "XSRF-TOKEN" {
			cookie = c.Value
		}
	}
	if embedded == "" || embedded != cookie {
		t.Fatalf("CSRFToken = %q, cookie = %q; want the same non-empty token", embedded, cookie)
	}
}

// Where VerifyCSRF did not run there is no token, and none is invented.
func TestCSRFTokenIsEmptyWithoutTheMiddleware(t *testing.T) {
	var embedded = "unset"
	a := app.Configure().WithConfig(config.M{"app": config.M{"name": "csrf-test", "env": "test"}}).
		WithRoutes([]app.RouteCallback{func(a app.App) {
			a.Router().Get("/page", func(c app.Context) error {
				embedded = CSRFToken(c)
				return nil
			})
		}})
	a.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/page", nil))
	if strings.TrimSpace(embedded) != "" {
		t.Fatalf("CSRFToken = %q without VerifyCSRF, want empty", embedded)
	}
}
