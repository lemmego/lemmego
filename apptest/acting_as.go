package apptest

import (
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strconv"

	"lemmego.org/app"
	"lemmego.org/auth"
	"lemmego.org/session"
)

// ActingAs authenticates every request this App sends from now on as user,
// until another ActingAs; ActingAs(nil) sends them as a guest again.
//
//	user := a.Create(factories.User)
//	a.ActingAs(user)
//	a.Get(a.Route("api.me")).Send().AssertStatus(200)
//
// user is a model or the id itself, a string or an integer. A model's id is
// what the application's auth.Users reports for it (ormauth's reads the
// primary key; see auth.Identifier), an auth.Account's ID, or else what its
// GetID() string method returns or its ID field holds. The request carries a
// verified subject and the application's own Users resolves it with ByID, as
// for a signed-in session or a token, so the handler receives the concrete
// user type it would in production. Request.ActingAs does the same for one
// request.
func (a *App) ActingAs(user any) *App {
	a.t.Helper()
	id, err := a.subjectOf(user)
	if err != nil {
		a.t.Fatalf("apptest: ActingAs: %v", err)
	}
	a.actingAs = id
	return a
}

// identified is a model that names its own id, as auth's UserProvider does.
type identified interface{ GetID() string }

// subjectOf is the id ActingAs authenticates as, asking the application's
// auth first.
func (a *App) subjectOf(user any) (string, error) {
	if id, ok := auth.IDOf(a.engine, user); ok {
		return id, nil
	}
	return subjectOf(user)
}

// subjectOf is the id ActingAs authenticates as: "" for nil (a guest).
func subjectOf(user any) (string, error) {
	if v := reflect.ValueOf(user); v.Kind() == reflect.Pointer && v.IsNil() {
		return "", nil // a nil *User is no user
	}
	switch u := user.(type) {
	case nil:
		return "", nil
	case string:
		return u, nil
	case identified:
		return u.GetID(), nil
	}
	v := reflect.ValueOf(user)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(v.Uint(), 10), nil
	case reflect.String:
		return v.String(), nil
	case reflect.Struct:
		// A value whose GetID has a pointer receiver: ask a copy.
		copied := reflect.New(v.Type())
		copied.Elem().Set(v)
		if u, ok := copied.Interface().(identified); ok {
			return u.GetID(), nil
		}
		if field := v.FieldByName("ID"); field.IsValid() && field.CanInterface() {
			if id, ok := field.Interface().(fmt.Stringer); ok { // a UUID
				return id.String(), nil
			}
			if field.Kind() != reflect.Struct {
				return subjectOf(field.Interface())
			}
		}
	}
	return "", fmt.Errorf("cannot tell the id of a %T: give the user (a model with a GetID() string method or an ID field) or its id", user)
}

// ForgetCookies removes the named cookies from the App's cookie jar, as a
// browser drops its session cookies when it restarts:
//
//	a.ForgetCookies("lemmego_session", "jwt") // a remember-me cookie stays
//
// It forgets them on every host the App has been answered from — its base
// URL, and each host a request was sent to with Request.Host — with the
// domain and path each was set with, as a browser forgets a cookie
// wherever it keeps it.
func (a *App) ForgetCookies(names ...string) *App {
	forget := make(map[string]bool, len(names))
	expired := make([]*http.Cookie, len(names))
	for i, name := range names {
		forget[name] = true
		expired[i] = &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1}
	}
	a.jar.SetCookies(a.baseURL, expired)
	a.cookiesMu.Lock()
	set := append([]setCookie(nil), a.cookieSet...)
	a.cookiesMu.Unlock()
	for _, cookie := range set {
		if forget[cookie.name] {
			a.jar.SetCookies(cookie.url, []*http.Cookie{{Name: cookie.name, Domain: cookie.domain, Path: cookie.path, MaxAge: -1}})
		}
	}
	return a
}

// setCookie is a cookie the App's jar was given: the URL whose response set
// it, and the name, domain and path it was set with, which are what the jar
// keeps it under and what forgetting it has to name.
type setCookie struct {
	url                *url.URL
	name, domain, path string
}

// setCookies hands the jar the cookies a response to u set, recording each
// for ForgetCookies.
func (a *App) setCookies(u *url.URL, cookies []*http.Cookie) {
	a.cookiesMu.Lock()
	for _, cookie := range cookies {
		seen := setCookie{url: u, name: cookie.Name, domain: cookie.Domain, path: cookie.Path}
		known := false
		for _, earlier := range a.cookieSet {
			if earlier.name == seen.name && earlier.domain == seen.domain && earlier.path == seen.path &&
				earlier.url.Scheme == u.Scheme && earlier.url.Host == u.Host && (seen.path != "" || earlier.url.Path == u.Path) {
				known = true
				break
			}
		}
		if !known {
			a.cookieSet = append(a.cookieSet, seen)
		}
	}
	a.cookiesMu.Unlock()
	a.jar.SetCookies(u, cookies)
}

// RestartBrowser drops the cookies a browser forgets when it restarts — the
// session cookie and auth's JWT cookie, neither of which carries an expiry —
// and keeps the rest, a remember-me cookie among them. It drops them on
// every host the App has been answered from, as ForgetCookies does:
//
//	a.Post("/api/login").JSON(map[string]any{…, "remember": true}).Send()
//	a.RestartBrowser()
//	a.Get("/api/me").Send().AssertStatus(200) // signed back in by the token
func (a *App) RestartBrowser() *App {
	names := []string{"jwt"}
	if cfg, ok := app.Lookup[*session.Config](a.engine); ok && cfg != nil {
		names = append(names, cfg.Cookie.Name)
	}
	return a.ForgetCookies(names...)
}
