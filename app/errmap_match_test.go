package app

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// billingError is a typed error an application maps by type: any value of it
// answers through its entry, whatever the fields hold.
type billingError struct {
	reason string
	err    error
}

func (e *billingError) Error() string { return "billing: " + e.reason }
func (e *billingError) Unwrap() error { return e.err }

var errQuotaReached = errors.New("quota reached")

// answering is an error map entry that answers with its own name, so a test
// can tell which entry handled the request.
func answering(name string) Handler {
	return func(c Context) error {
		return c.SetStatus(http.StatusTeapot).Text([]byte(name))
	}
}

func serveWithErrMap(t *testing.T, errMap ErrMap, err error) *httptest.ResponseRecorder {
	t.Helper()
	a := testErrorHandlerApp(t, false)
	a.errMap = errMap
	a.Router().Get("/answer", func(c Context) error { return err })
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/answer", nil)
	r.Header.Set("Accept", "application/json")
	mustServe(a).ServeHTTP(w, r)
	return w
}

// An entry answers its error wrapped as well as bare: a sentinel by
// errors.Is, a type by errors.As. Entries were looked up by the returned
// error's own type, so fmt.Errorf("…: %w", app.ErrForbidden) — a
// *fmt.wrapError — missed the ErrForbidden entry and got the built-in 403.
func TestErrMapEntriesMatchWrappedErrors(t *testing.T) {
	errMap := ErrMap{
		ErrForbidden:           answering("forbidden"),
		errQuotaReached:        answering("quota"),
		&billingError{}:        answering("billing"),
		ErrUnprocessableEntity: answering("unprocessable"),
	}
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"bare sentinel":          {ErrForbidden, "forbidden"},
		"wrapped sentinel":       {fmt.Errorf("editing post 4: %w", ErrForbidden), "forbidden"},
		"twice-wrapped sentinel": {fmt.Errorf("handler: %w", fmt.Errorf("policy: %w", ErrForbidden)), "forbidden"},
		"joined sentinel":        {errors.Join(errors.New("first"), ErrForbidden), "forbidden"},
		"same type, other value": {c403(), "forbidden"},
		"wrapped plain sentinel": {fmt.Errorf("upload: %w", errQuotaReached), "quota"},
		"wrapped typed error":    {fmt.Errorf("charge: %w", &billingError{reason: "card declined"}), "billing"},
	} {
		t.Run(name, func(t *testing.T) {
			w := serveWithErrMap(t, errMap, tc.err)
			if w.Code != http.StatusTeapot || w.Body.String() != tc.want {
				t.Fatalf("%v answered %d %q; want the %q entry", tc.err, w.Code, w.Body.String(), tc.want)
			}
		})
	}
}

// c403 is a *ForbiddenError other than the ErrForbidden sentinel, as
// c.Forbidden(err) returns: the entry is a type entry for it too.
func c403() error {
	return &ForbiddenError{HttpMessage{http.StatusForbidden, "forbidden: not yours"}}
}

// The outermost error that has an entry answers, so a typed error that wraps
// a mapped sentinel is answered by its own entry.
func TestErrMapPrefersTheOutermostMatch(t *testing.T) {
	errMap := ErrMap{
		errQuotaReached: answering("quota"),
		&billingError{}: answering("billing"),
	}
	err := fmt.Errorf("checkout: %w", &billingError{reason: "over quota", err: errQuotaReached})
	if w := serveWithErrMap(t, errMap, err); w.Body.String() != "billing" {
		t.Fatalf("answered %q; want the billing entry, the outer of the two", w.Body.String())
	}
}

// A plain errors.New sentinel is matched by identity, never by its type: every
// errors.New error shares that type, so matching by it answered unrelated
// errors through the sentinel's entry.
func TestErrMapDoesNotMatchAnUnrelatedPlainError(t *testing.T) {
	errMap := ErrMap{errQuotaReached: answering("quota")}
	w := serveWithErrMap(t, errMap, errors.New("disk on fire"))
	if w.Code == http.StatusTeapot {
		t.Fatalf("an unrelated errors.New error answered through the quota entry: %q", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "disk on fire") {
		t.Fatalf("got %d %q; want the built-in 500 answer", w.Code, w.Body.String())
	}
}

// Of two entries with the same type, the one that is the returned error
// answers it. By type alone the map's iteration order picked one of them.
func TestErrMapMatchesTheIdenticalEntryBeforeItsType(t *testing.T) {
	errA := &billingError{reason: "a"}
	errB := &billingError{reason: "b"}
	for range 16 {
		errMap := ErrMap{errA: answering("a"), errB: answering("b")}
		if w := serveWithErrMap(t, errMap, fmt.Errorf("wrapped: %w", errB)); w.Body.String() != "b" {
			t.Fatalf("errB answered through %q; want its own entry", w.Body.String())
		}
	}
}
