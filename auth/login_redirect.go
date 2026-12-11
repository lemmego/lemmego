package auth

import (
	"net/http"
	"strings"

	"lemmego.org/app"
)

// IntendedKey is the session key holding the page a signed-out browser
// asked for before Protected sent it to the login page.
const IntendedKey = "auth:intended"

// redirectsToLogin reports whether a request Protected refuses should be
// sent to the login page rather than answered 401: a LoginRoute is set and
// the request does not want JSON. An Inertia visit asks for HTML, so it is
// redirected too, and the client follows the redirect to the login page.
func (a *Auth) redirectsToLogin(c app.Context) bool {
	return a.loginRoute != "" && !c.WantsJSON()
}

// redirectToLogin remembers a GET request's page, so signing in can return
// to it, and redirects to the login page. A request that changed something
// is not remembered, since replaying it as a GET after sign-in would not
// repeat it, and is redirected with 303: after a 302 a browser may repeat the
// PUT, PATCH or DELETE against the login page, which is why Inertia requires
// 303 there.
func (a *Auth) redirectToLogin(c app.Context) error {
	r := c.Request()
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		c.SetStatus(http.StatusSeeOther)
		return c.Redirect(a.loginRoute)
	}
	if a.sess != nil {
		a.sess.Put(c.RequestContext(), IntendedKey, r.URL.RequestURI())
	}
	return c.Redirect(a.loginRoute)
}

// Intended returns the page the browser asked for before it was sent to
// sign in, and forgets it; with none, fallback. Only a path on this host is
// returned, so a crafted session value cannot turn the login form into an
// open redirect.
func Intended(c app.Context, fallback string) string {
	a := Get(c.App())
	if a == nil || a.sess == nil {
		return fallback
	}
	path, ok := a.sess.PopAs[string](c.RequestContext(), IntendedKey)
	if !ok || !localPath(path) {
		return fallback
	}
	return path
}

// localPath accepts "/x" but not "//host/x" or "/\\host/x", which browsers
// read as another host.
func localPath(path string) bool {
	return strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") && !strings.HasPrefix(path, "/\\")
}
