package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/app"
)

// redirectOf is where c redirected, or "".
func redirectOf(c app.Context) string { return c.ResponseWriter().Header().Get("Location") }

// passedOn reports whether a middleware let the request through: no error,
// no redirect, nothing written. A context outside the router has no handler
// chain, so Next returns nil without calling anything.
func passedOn(c app.Context, err error) bool {
	return err == nil && redirectOf(c) == "" && c.ResponseWriter().(*httptest.ResponseRecorder).Body.Len() == 0
}

// statusOf is the HTTP status err carries, or 0.
func statusOf(err error) int {
	var httpErr app.HttpError
	if errors.As(err, &httpErr) {
		return httpErr.GetHttpMessage().Status
	}
	return 0
}

func TestAuthenticationFacadeFunctionsUseTheRegisteredAuth(t *testing.T) {
	provider := (&Provider{Configure: func(cfg *Config, _ *app.ConfigContext) {
		cfg.DisableSession = true
		cfg.JwtSecret = "facade-test-secret"
		cfg.HomeRoute = "/home"
	}}).WithConfig(&Opts{
		UserLoader: func(_ app.Context, id string) (any, error) {
			if id != "42" {
				return nil, ErrUserNotFound
			}
			return &testUser{ID: id, Email: "ada@example.test"}, nil
		},
	})
	application := app.Configure(app.WithProviders([]app.Provider{provider}))
	if err := application.Boot(); err != nil {
		t.Fatal(err)
	}
	if got := Get(application); got == nil {
		t.Fatal("Get() did not resolve the configured auth service")
	}

	newContext := func() app.Context {
		return app.NewContext(application, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}

	guest := newContext()
	if err := Guest(guest); !passedOn(guest, err) {
		t.Fatalf("Guest() for anonymous request = %v, redirect=%q", err, redirectOf(guest))
	}
	guest = newContext()
	SetSubject(guest, "42")
	if err := Guest(guest); err != nil || redirectOf(guest) != "/home" {
		t.Fatalf("Guest() for authenticated request = %v, redirect=%q", err, redirectOf(guest))
	}

	protected := newContext()
	SetSubject(protected, "42")
	if err := Protected(protected); !passedOn(protected, err) {
		t.Fatalf("Protected() with a valid subject = %v", err)
	}
	anonymous := newContext()
	if err := Protected(anonymous); statusOf(err) != http.StatusUnauthorized {
		t.Fatalf("Protected() without credentials = %v", err)
	}

	optional := newContext()
	if err := OptionalAuth(optional); !passedOn(optional, err) {
		t.Fatalf("OptionalAuth() without credentials = %v", err)
	}
	SetSubject(optional, "42")
	if err := OptionalAuth(optional); err != nil {
		t.Fatalf("OptionalAuth() with a valid subject = %v", err)
	}
	if id, ok := UserID(optional); !ok || id != "42" {
		t.Fatalf("UserID() = %q, %v", id, ok)
	}
	if !IsAuthenticated(optional) || AuthUser(optional) == nil {
		t.Fatal("authentication helpers did not expose the loaded user")
	}

	login := newContext()
	result := Login(login, testLoginUser(t), "user@example.com", "password")
	if result.Err != nil || result.JwtToken == "" || len(cookiesOf(login)) == 0 {
		t.Fatalf("Login() = %#v", result)
	}
	loginAs := newContext()
	result = LoginAs(loginAs, testLoginUser(t))
	if result.Err != nil || result.JwtToken == "" {
		t.Fatalf("LoginAs() = %#v", result)
	}
	Logout(loginAs)
	if jwt := cookieOf(loginAs, "jwt"); jwt == nil || jwt.Value != "" {
		t.Fatalf("Logout() did not expire the JWT cookie: %#v", cookiesOf(loginAs))
	}

	if got := (&User{ID: 7, Email: "ada@example.test", Password: "hash"}).GetID(); got != "7" {
		t.Fatalf("User.GetID() = %q", got)
	}
	if got := (&User{Email: "ada@example.test"}).GetUsername(); got != "ada@example.test" {
		t.Fatalf("User.GetUsername() = %q", got)
	}
	if got := (&User{Password: "hash"}).GetPassword(); got != "hash" {
		t.Fatalf("User.GetPassword() = %q", got)
	}
}
