package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"lemmego.org/app"
)

// memRemember is a RememberStore in memory.
type memRemember struct {
	mu     sync.Mutex
	tokens map[string]RememberToken
}

func (m *memRemember) Save(_ context.Context, t RememberToken) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokens[t.Selector] = t
	return nil
}

func (m *memRemember) Find(_ context.Context, selector string) (RememberToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[selector]
	if !ok {
		return RememberToken{}, ErrRememberTokenNotFound
	}
	return t, nil
}

func (m *memRemember) Delete(_ context.Context, selector string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tokens, selector)
	return nil
}

func (m *memRemember) DeleteUser(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for selector, t := range m.tokens {
		if t.UserID == id {
			delete(m.tokens, selector)
		}
	}
	return nil
}

func (m *memRemember) selectors() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for selector := range m.tokens {
		out = append(out, selector)
	}
	return out
}

// newRememberAuth is an Auth with one account and one remember-me token for
// it, and the request a restarted browser makes: no session, only the token's
// cookie. With sessions, or without: signed in by a JWT cookie alone, every
// Context of a request finds the request anonymous until the remember-me
// cookie answers.
func newRememberAuth(t *testing.T, sessions bool) (*Auth, *memRemember, context.Context, *http.Request, string) {
	t.Helper()
	a, ctx := &Auth{jwtSecret: []byte("a-secret-for-the-jwt-of-this-test")}, context.Background()
	if sessions {
		a, ctx = newSessionAuth(t)
	}
	account := Account{ID: "1", PasswordHash: "$2a$04$hash", User: &testUser{ID: "1"}}
	a.users = mapUsers{"ada@example.com": account}
	store := &memRemember{tokens: map[string]RememberToken{}}
	a.remember = store
	const selector, validator = "selectorselectorselector", "validatorvalidatorvalidatorvalidator"
	if err := store.Save(ctx, RememberToken{
		Selector: selector, Hash: hashValidator(validator), UserID: "1",
		Fingerprint: fingerprint(account.PasswordHash), ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: RememberCookie, Value: selector + ":" + validator})
	return a, store, app.WithMemo(ctx), r, selector
}

// A Context with no response writer cannot send the cookie that would replace
// a remember-me token, so Check there leaves the token alone and answers as
// for an anonymous request. It used to replace the token and then panic
// setting the cookie, and a hook that recovered the panic left the browser
// holding a token that no longer existed.
func TestAWriterlessContextSpendsNoRememberToken(t *testing.T) {
	a, store, ctx, r, selector := newRememberAuth(t, true)
	c := app.NewContext(nil, nil, r.WithContext(ctx))
	if err := a.Check(c); err == nil {
		t.Fatal("Check on a writer-less Context signed the request in by its remember-me cookie")
	}
	if got := store.selectors(); len(got) != 1 || got[0] != selector {
		t.Fatalf("tokens after Check on a writer-less Context = %v; want only %q, untouched", got, selector)
	}

	// The request's own Context, which can answer, then signs it in.
	routed := newCheckContext(ctx, r)
	if err := a.Check(routed); err != nil {
		t.Fatalf("Check on the request's Context: %v", err)
	}
	if replaced := cookieOf(routed, RememberCookie); replaced == nil || replaced.MaxAge <= 0 {
		t.Fatalf("the request's Context sent remember cookie %+v; want the replacement", replaced)
	}
}

// Two Contexts built from one request spend its remember-me token once. The
// second used to look the token up after the first had replaced it, find it
// gone and expire the cookie — on the same response that carried the
// replacement, so the browser kept the expiry and lost the sign-in. With
// sessions the second finds the session the first started; signed in by JWT
// alone it has only the cookie, and the request's memo of its answer.
func TestTwoContextsOfOneRequestSpendTheRememberTokenOnce(t *testing.T) {
	a, store, ctx, r, selector := newRememberAuth(t, false)
	w := httptest.NewRecorder()
	first := app.NewContext(nil, w, r.WithContext(ctx))
	second := app.NewContext(nil, w, r.WithContext(ctx))
	for i, c := range []app.Context{first, second} {
		if err := a.Check(c); err != nil {
			t.Fatalf("Check on Context %d: %v", i+1, err)
		}
		if id, _ := UserID(c); id != "1" {
			t.Fatalf("Context %d is signed in as %q; want 1", i+1, id)
		}
	}
	var sent []string
	for _, c := range (&http.Response{Header: w.Header()}).Cookies() {
		if c.Name == RememberCookie {
			sent = append(sent, c.Value)
		}
	}
	if len(sent) != 1 || sent[0] == "" {
		t.Fatalf("remember cookies on the response = %q; want exactly one replacement", sent)
	}
	replacement, _, _ := strings.Cut(sent[0], ":")
	if got := store.selectors(); len(got) != 1 || got[0] != replacement || replacement == selector {
		t.Fatalf("tokens stored = %v; want only the replacement %q", got, replacement)
	}
}

// A store that cannot prune.
type keepingStore struct{ memRemember }

// PruneRememberTokens hands the store the time it is given and reports
// what it deleted; with no store there is nothing to prune, and a store that
// cannot prune says so.
func TestPruneRememberTokensAsksTheStore(t *testing.T) {
	pruner := &countingPruner{}
	a := &Auth{remember: pruner}
	at := time.Date(2027, 1, 25, 10, 30, 0, 0, time.UTC)
	if n, err := a.PruneRememberTokens(context.Background(), at); err != nil || n != 3 || !pruner.at.Equal(at) {
		t.Fatalf("PruneRememberTokens = %d, %v at %v; want 3 at %v", n, err, pruner.at, at)
	}
	if n, err := (&Auth{}).PruneRememberTokens(context.Background(), at); err != nil || n != 0 {
		t.Fatalf("with no store: %d, %v", n, err)
	}
	if _, err := (&Auth{remember: &keepingStore{}}).PruneRememberTokens(context.Background(), at); !errors.Is(err, ErrRememberPruneUnsupported) {
		t.Fatalf("a store that cannot prune: %v, want ErrRememberPruneUnsupported", err)
	}
}

type countingPruner struct {
	memRemember
	at time.Time
}

func (p *countingPruner) PruneExpired(_ context.Context, now time.Time) (int64, error) {
	p.at = now
	return 3, nil
}
