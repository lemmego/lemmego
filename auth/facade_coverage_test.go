package auth

import (
	"testing"

	"lemmego.org/app"
)

type facadeContext struct {
	*checkContext
	application  app.App
	redirect     string
	nextCalls    int
	unauthorized error
	internal     error
}

func (c *facadeContext) App() app.App               { return c.application }
func (c *facadeContext) Next() error                { c.nextCalls++; return nil }
func (c *facadeContext) Redirect(path string) error { c.redirect = path; return nil }
func (c *facadeContext) Unauthorized(err ...error) error {
	if len(err) > 0 {
		c.unauthorized = err[0]
	}
	return c.unauthorized
}
func (c *facadeContext) InternalServerError(err ...error) error {
	if len(err) > 0 {
		c.internal = err[0]
	}
	return c.internal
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

	newContext := func() *facadeContext {
		return &facadeContext{checkContext: newCheckContext(nil, nil), application: application}
	}

	guest := newContext()
	if err := Guest(guest); err != nil || guest.nextCalls != 1 {
		t.Fatalf("Guest() for anonymous request = %v, next calls=%d", err, guest.nextCalls)
	}
	guest = newContext()
	SetSubject(guest, "42")
	if err := Guest(guest); err != nil || guest.redirect != "/home" {
		t.Fatalf("Guest() for authenticated request = %v, redirect=%q", err, guest.redirect)
	}

	protected := newContext()
	SetSubject(protected, "42")
	if err := Protected(protected); err != nil || protected.nextCalls != 1 {
		t.Fatalf("Protected() with a valid subject = %v, next calls=%d", err, protected.nextCalls)
	}
	anonymous := newContext()
	if err := Protected(anonymous); err == nil || anonymous.unauthorized == nil {
		t.Fatalf("Protected() without credentials = %v, unauthorized=%v", err, anonymous.unauthorized)
	}

	optional := newContext()
	if err := OptionalAuth(optional); err != nil || optional.nextCalls != 1 {
		t.Fatalf("OptionalAuth() without credentials = %v, next calls=%d", err, optional.nextCalls)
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
	if result.Err != nil || result.JwtToken == "" || len(login.cookies) == 0 {
		t.Fatalf("Login() = %#v", result)
	}
	loginAs := newContext()
	result = LoginAs(loginAs, testLoginUser(t))
	if result.Err != nil || result.JwtToken == "" {
		t.Fatalf("LoginAs() = %#v", result)
	}
	Logout(loginAs)
	if len(loginAs.cookies) == 0 || loginAs.cookies[len(loginAs.cookies)-1].Name != "jwt" || loginAs.cookies[len(loginAs.cookies)-1].Value != "" {
		t.Fatalf("Logout() did not expire the JWT cookie: %#v", loginAs.cookies)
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
