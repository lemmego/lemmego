package apptest_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/apptest"
)

// cookieRoutes sets cookies the way applications do — host-only at the
// root, under a path, and for a parent domain — and echoes which of them
// come back.
func cookieRoutes() app.RouteCallback {
	return func(a app.App) {
		a.Router().Get("/set", func(c app.Context) error {
			c.SetCookie(&http.Cookie{Name: "jwt", Value: "j-" + c.Request().Host, Path: "/"})
			c.SetCookie(&http.Cookie{Name: "remember_token", Value: "r-" + c.Request().Host, Path: "/", MaxAge: 3600})
			return c.Text([]byte("set"))
		})
		a.Router().Get("/api/set", func(c app.Context) error {
			// No Path: the jar keeps it under /api, the request's directory.
			c.SetCookie(&http.Cookie{Name: "jwt", Value: "api-" + c.Request().Host})
			return c.Text([]byte("set"))
		})
		a.Router().Get("/set-domain", func(c app.Context) error {
			c.SetCookie(&http.Cookie{Name: "jwt", Value: "domain", Path: "/", Domain: "example.test"})
			return c.Text([]byte("set"))
		})
		echo := func(c app.Context) error {
			var names []string
			for _, cookie := range c.Request().Cookies() {
				names = append(names, cookie.Name+"="+cookie.Value)
			}
			return c.Text([]byte(strings.Join(names, ",")))
		}
		a.Router().Get("/cookies", echo)
		a.Router().Get("/api/cookies", echo)
	}
}

// ForgetCookies and RestartBrowser forget the named cookies on every host
// the App has been answered from — its own and each one a request was sent
// to with Host — under whatever path and domain each was set with, and keep
// the others.
func TestForgetCookiesForgetsThemOnEveryHost(t *testing.T) {
	a := apptest.New(t, apptest.WithBaseURL("http://console.example.test"), apptest.WithRoutes(cookieRoutes()))
	a.Get("/set").Send().AssertStatus(http.StatusOK)
	a.Get("/set").Host("portal.example.test").Send().AssertStatus(http.StatusOK)
	a.Get("/api/set").Host("portal.example.test").Send().AssertStatus(http.StatusOK)

	if got := a.Get("/api/cookies").Host("portal.example.test").Send().Text(); !strings.Contains(got, "jwt=api-portal.example.test") {
		t.Fatalf("the portal's /api cookies before: %q", got)
	}
	a.RestartBrowser()
	for _, request := range []struct{ host, path string }{
		{"", "/cookies"}, {"portal.example.test", "/cookies"}, {"portal.example.test", "/api/cookies"},
	} {
		r := a.Get(request.path)
		if request.host != "" {
			r = r.Host(request.host)
		}
		got := r.Send().Text()
		if strings.Contains(got, "jwt=") {
			t.Errorf("%s%s still sends a jwt cookie after RestartBrowser: %q", request.host, request.path, got)
		}
		if !strings.Contains(got, "remember_token=") {
			t.Errorf("%s%s lost its remember_token cookie: %q", request.host, request.path, got)
		}
	}

	a.Get("/set-domain").Host("portal.example.test").Send().AssertStatus(http.StatusOK)
	if got := a.Get("/cookies").Send().Text(); !strings.Contains(got, "jwt=domain") {
		t.Fatalf("the parent domain's cookie did not reach the console: %q", got)
	}
	a.ForgetCookies("jwt", "remember_token")
	if got := a.Get("/cookies").Send().Text(); got != "" {
		t.Errorf("the console still sends %q after ForgetCookies", got)
	}
	if got := a.Get("/cookies").Host("portal.example.test").Send().Text(); got != "" {
		t.Errorf("the portal still sends %q after ForgetCookies", got)
	}
}

// Now is the App's clock, frozen or travelled.
func TestNowIsTheAppsClock(t *testing.T) {
	a := apptest.New(t)
	at := time.Date(2027, 3, 1, 9, 0, 0, 0, time.UTC)
	a.FreezeTime(at)
	if !a.Now().Equal(at) {
		t.Fatalf("Now = %v with the clock frozen at %v", a.Now(), at)
	}
	a.Travel(time.Hour)
	if want := at.Add(time.Hour); !a.Now().Equal(want) || !a.Now().Equal(a.Clock().Now()) {
		t.Fatalf("Now = %v after an hour's travel, want %v", a.Now(), want)
	}
}
