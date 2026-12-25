package app

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lemmego.org/shared"
)

// serveReturning serves one GET route whose handler returns err, and reports
// a panic as a test failure rather than letting it take down the binary.
func serveReturning(t *testing.T, err error) (w *httptest.ResponseRecorder) {
	t.Helper()
	a := testErrorHandlerApp(t, false)
	a.Router().Get("/answer", func(c Context) error { return err })
	w = httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/answer", nil)
	r.Header.Set("Accept", "application/json")
	defer func() {
		if p := recover(); p != nil {
			t.Fatalf("serving a handler returning %v panicked: %v", err, p)
		}
	}()
	mustServe(a).ServeHTTP(w, r)
	return w
}

// A handler returning an M answers with its JSON and 200, whether the M comes
// back as it is or wrapped: errors.As found a wrapped M, and the dispatcher
// then asserted the wrapper itself to M and panicked.
func TestAHandlerReturningAnMRendersItsJSONWrappedOrNot(t *testing.T) {
	answer := M{"queued": true}
	for name, err := range map[string]error{
		"unwrapped":   answer,
		"fmt.Errorf":  fmt.Errorf("enqueue: %w", answer),
		"errors.Join": errors.Join(errors.New("first"), answer),
	} {
		t.Run(name, func(t *testing.T) {
			w := serveReturning(t, err)
			if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"queued":true}` {
				t.Fatalf("%d %s; want 200 {\"queued\":true}", w.Code, w.Body.String())
			}
		})
	}
}

// A wrapped ValidationErrors answers 422 with its messages, the same as an
// unwrapped one; it answered "errors": {}, the wrapper marshalled in its place.
func TestAWrappedValidationErrorsRendersItsMessages(t *testing.T) {
	verrs := shared.ValidationErrors{"name": {"The name is required."}}
	for name, err := range map[string]error{
		"unwrapped":   verrs,
		"fmt.Errorf":  fmt.Errorf("create person: %w", verrs),
		"errors.Join": errors.Join(errors.New("first"), verrs),
	} {
		t.Run(name, func(t *testing.T) {
			w := serveReturning(t, err)
			want := `{"errors":{"name":["The name is required."]}}`
			if w.Code != http.StatusUnprocessableEntity || strings.TrimSpace(w.Body.String()) != want {
				t.Fatalf("%d %s; want 422 %s", w.Code, w.Body.String(), want)
			}
		})
	}
}

// Returning an M as the error still answers with its JSON in v0.8, and says
// once per process that it is deprecated, naming the route and the
// replacement, so an application finds the handlers to change before v0.9
// stops compiling them.
func TestReturningAnMWarnsOnceThatItIsDeprecated(t *testing.T) {
	var logs strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	a := testErrorHandlerApp(t, false)
	a.Router().Get("/legacy", func(c Context) error { return M{"ok": true} })
	handler := mustServe(a)
	for range 3 {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/legacy", nil)
		r.Header.Set("Accept", "application/json")
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
			t.Fatalf("%d %s; want 200 {\"ok\":true}", w.Code, w.Body.String())
		}
	}
	got := logs.String()
	if n := strings.Count(got, "deprecated"); n != 1 {
		t.Fatalf("%d deprecation warnings, want 1:\n%s", n, got)
	}
	if !strings.Contains(got, "c.JSON") || !strings.Contains(got, "/legacy") {
		t.Fatalf("the warning names neither the replacement nor the route:\n%s", got)
	}
}
