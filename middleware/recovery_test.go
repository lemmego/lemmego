package middleware

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lemmego/api/app"
	"github.com/lemmego/api/config"
)

func recoveryRequest(t *testing.T, opts *RecoveryOpts, accept string) *httptest.ResponseRecorder {
	t.Helper()
	a := app.Configure().WithConfig(config.M{"app": config.M{"name": "recovery-test", "env": "test"}}).
		WithMiddlewares([]app.Handler{RecoveryWithOpts(opts)}).
		WithRoutes([]app.RouteCallback{func(a app.App) {
			a.Router().Get("/panic", func(app.Context) error { panic("boom") })
		}})
	r := httptest.NewRequest(http.MethodGet, "/panic?debug=true", nil)
	r.Header.Set("Accept", accept)
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	return w
}

func TestRecoveryHandlesHTMLAndJSONPanicResponses(t *testing.T) {
	defaultHTML := recoveryRequest(t, &RecoveryOpts{}, "text/html")
	if defaultHTML.Code != http.StatusInternalServerError || !strings.Contains(defaultHTML.Body.String(), "Internal Server Error") {
		t.Fatalf("default HTML recovery = %d %q", defaultHTML.Code, defaultHTML.Body.String())
	}

	debugHTML := recoveryRequest(t, &RecoveryOpts{EnableStackTraceInResponse: true}, "text/html")
	if debugHTML.Code != http.StatusInternalServerError || !strings.Contains(debugHTML.Body.String(), "Panic Recovered") || !strings.Contains(debugHTML.Body.String(), "boom") {
		t.Fatalf("debug HTML recovery = %d %q", debugHTML.Code, debugHTML.Body.String())
	}

	productionJSON := recoveryRequest(t, &RecoveryOpts{}, "application/json")
	if productionJSON.Code != http.StatusInternalServerError || !strings.Contains(productionJSON.Body.String(), `"error":"Internal Server Error"`) {
		t.Fatalf("JSON recovery = %d %q", productionJSON.Code, productionJSON.Body.String())
	}

	debugJSON := recoveryRequest(t, &RecoveryOpts{EnableStackTraceInResponse: true}, "application/json")
	if debugJSON.Code != http.StatusInternalServerError || !strings.Contains(debugJSON.Body.String(), `"panic":"boom"`) || !strings.Contains(debugJSON.Body.String(), `"stack_trace":`) {
		t.Fatalf("debug JSON recovery = %d %q", debugJSON.Code, debugJSON.Body.String())
	}

	jsonAndHTML := recoveryRequest(t, &RecoveryOpts{}, "application/json, text/html")
	if !strings.Contains(jsonAndHTML.Body.String(), "Internal Server Error") {
		t.Fatal("HTML should be preferred when the request accepts both formats")
	}
}

func TestRecoveryUsesCustomCallback(t *testing.T) {
	called := false
	a := app.Configure().WithConfig(config.M{"app": config.M{"name": "recovery-test", "env": "test"}}).
		WithMiddlewares([]app.Handler{RecoveryWithCustomFunc(func(c *app.Context, value any) {
			called = true
			if value != "custom" || (*c).Request().URL.Path != "/panic" {
				t.Errorf("custom recovery received %v at %s", value, (*c).Request().URL.Path)
			}
		})}).
		WithRoutes([]app.RouteCallback{func(a app.App) {
			a.Router().Get("/panic", func(app.Context) error { panic("custom") })
		}})
	a.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/panic", nil))
	if !called {
		t.Fatal("custom recovery callback was not called")
	}
}

type stringPanic string

func (s stringPanic) String() string { return string(s) }

func TestPanicFormattingHelpers(t *testing.T) {
	for _, tt := range []struct {
		value any
		want  string
	}{
		{nil, "unknown panic"}, {"string panic", "string panic"},
		{errors.New("error panic"), "error panic"}, {stringPanic("stringer panic"), "stringer panic"}, {42, "42"},
	} {
		if got := GetPanicMessage(tt.value); got != tt.want {
			t.Errorf("GetPanicMessage(%v) = %q, want %q", tt.value, got, tt.want)
		}
	}
	if got := getStackTrace("panic text"); !strings.Contains(got, "Panic: panic text") || !strings.Contains(got, "Stack Trace:") {
		t.Fatalf("getStackTrace = %q", got)
	}
	formatted := PrettyPrintStackTrace("\n goroutine 1 [running]: \nmain.call()\ncreated by main.start\n")
	for _, want := range []string{"Stack Trace:", "goroutine 1", "main.call()", "created by main.start"} {
		if !strings.Contains(formatted, want) {
			t.Errorf("PrettyPrintStackTrace omitted %q from %q", want, formatted)
		}
	}
	if fmt.Sprint(GetPanicMessage(fmt.Errorf("wrapped: %w", errors.New("cause")))) != "wrapped: cause" {
		t.Fatal("error panic should use Error()")
	}
}

func TestRecovererHTTPMiddlewarePassesRequestsThrough(t *testing.T) {
	called := false
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	Recoverer()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(w, r)
	if !called || w.Code != http.StatusNoContent {
		t.Fatalf("Recoverer pass-through = called %v, status %d", called, w.Code)
	}
}
