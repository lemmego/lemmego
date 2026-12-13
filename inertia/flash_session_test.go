package inertia

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alexedwards/scs/v2"
	"github.com/alexedwards/scs/v2/memstore"
	"lemmego.org/session"
)

// A flash set before a redirect is shown by the page the redirect lands on,
// once — even when the request that set it renewed the session id, as a
// login does. The in-memory store dropped every such flash: it keyed them by
// a "sessionID" context value nothing set.
func TestSessionFlashReachesTheNextRequestOnce(t *testing.T) {
	sess := session.New(memstore.New(), scs.SessionCookie{Name: "test_session", Path: "/"})
	store := NewSessionFlash(sess)

	var seen []Flash
	var seenErrors []ValidationErrors
	handler := sess.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		switch r.URL.Path {
		case "/set":
			if err := store.Flash(ctx, Flash{"success": "Saved."}); err != nil {
				t.Errorf("Flash: %v", err)
			}
			if err := store.FlashErrors(ctx, ValidationErrors{"title": "Too short."}); err != nil {
				t.Errorf("FlashErrors: %v", err)
			}
			if err := sess.RenewToken(ctx); err != nil {
				t.Errorf("RenewToken: %v", err)
			}
		default:
			flash, _ := store.GetFlash(ctx)
			errors, _ := store.GetErrors(ctx)
			seen, seenErrors = append(seen, flash), append(seenErrors, errors)
		}
	}))

	set := httptest.NewRecorder()
	handler.ServeHTTP(set, httptest.NewRequest(http.MethodPost, "/set", nil))
	cookies := set.Result().Cookies()
	for range 2 {
		request := httptest.NewRequest(http.MethodGet, "/page", nil)
		for _, cookie := range cookies {
			request.AddCookie(cookie)
		}
		handler.ServeHTTP(httptest.NewRecorder(), request)
	}

	if len(seen) != 2 || seen[0]["success"] != "Saved." || seenErrors[0]["title"] != "Too short." {
		t.Fatalf("first page saw flash %v and errors %v, want the success and the title error", seen, seenErrors)
	}
	if len(seen[1]) != 0 || len(seenErrors[1]) != 0 {
		t.Fatalf("second page saw flash %v and errors %v, want nothing: a flash is shown once", seen[1], seenErrors[1])
	}
}

// A request the session middleware did not load has nothing to carry and
// nowhere to read from; scs panics on such a context, the store must not.
func TestSessionFlashWithoutALoadedSessionIsEmpty(t *testing.T) {
	store := NewSessionFlash(session.New(memstore.New(), scs.SessionCookie{Name: "test_session", Path: "/"}))
	ctx := context.Background()
	if err := store.Flash(ctx, Flash{"success": "x"}); err != nil {
		t.Fatalf("Flash = %v", err)
	}
	if flash, err := store.GetFlash(ctx); err != nil || len(flash) != 0 {
		t.Fatalf("GetFlash = %v, %v, want empty", flash, err)
	}
}
