package templ

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lemmego.org/app"
)

type componentFunc func(context.Context, io.Writer) error

func (f componentFunc) Render(ctx context.Context, w io.Writer) error { return f(ctx, w) }

func TestRenderSetsContentTypeAndDefaultStatus(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx := app.NewContext(nil, recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	response := New(ctx, componentFunc(func(_ context.Context, w io.Writer) error {
		_, err := io.WriteString(w, "rendered")
		return err
	}))

	if err := response.Render(io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := recorder.Header().Get("content-type"); got != "text/html" {
		t.Errorf("content-type = %q, want text/html", got)
	}
	if recorder.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", recorder.Code)
	}
	if got := recorder.Body.String(); got != "rendered" {
		t.Errorf("body = %q, want rendered", got)
	}
}

func TestRespondUsesContextRendererAndReturnsComponentError(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx := app.NewContext(nil, recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	wantErr := errors.New("component failed")
	component := componentFunc(func(_ context.Context, w io.Writer) error {
		_, _ = io.WriteString(w, "partial")
		return wantErr
	})

	err := Respond(ctx, component)
	if !errors.Is(err, wantErr) {
		t.Fatalf("Respond error = %v, want %v", err, wantErr)
	}
	if got := recorder.Body.String(); !strings.Contains(got, "partial") {
		t.Errorf("body = %q, want rendered component output", got)
	}
	if recorder.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", recorder.Code)
	}

}
