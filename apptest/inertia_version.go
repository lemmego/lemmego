package apptest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"

	"lemmego.org/app"
	"lemmego.org/inertia"
)

// dataPagePattern finds the page payload Inertia embeds in a document.
var dataPagePattern = regexp.MustCompile(`(?s)<script[^>]*data-page[^>]*>(.*?)</script>`)

// inertiaVersion returns the application's current asset version, discovering
// it once and caching it for the life of the App.
//
// It is discovered rather than configured because only the application knows
// it: the version is a hash of the Vite manifest, computed at boot from a file
// that may not even exist yet. Asking every test to pass it would be asking
// them to recompute something the application already did.
//
// It is asked of the application's own Inertia instance, which reports the
// version its middleware compares against. Failing that — an application
// that registers no Inertia provider — discovery is a plain GET of "/",
// whose rendered document carries the version inside the data-page payload.
// That probe only works where "/" renders a page: an application whose root
// redirects, to a login or to a tenant, yields no version, and every Inertia
// request it then makes is answered 409.
//
// An application with no asset version — no manifest, or versioning switched
// off — yields "", which is exactly what such an application expects a client
// to send.
func (a *App) inertiaVersion() string {
	if a.inertiaVersionKnown {
		return a.cachedInertiaVersion
	}
	a.inertiaVersionKnown = true

	if instance, ok := app.Lookup[*inertia.Inertia](a.engine); ok && instance != nil {
		a.cachedInertiaVersion = instance.Version()
		return a.cachedInertiaVersion
	}

	recorder := httptest.NewRecorder()
	probe := httptest.NewRequest(http.MethodGet, a.baseURL.String()+"/", nil)
	a.handler.ServeHTTP(recorder, probe)

	match := dataPagePattern.FindSubmatch(recorder.Body.Bytes())
	if match == nil {
		return ""
	}
	var page struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(match[1], &page); err != nil {
		return ""
	}
	a.cachedInertiaVersion = page.Version
	return page.Version
}
