package inertia

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
)

// versionProbeComponent names the page Version renders. Nothing renders it
// for a visitor; it exists only to carry the version out of gonertia.
const versionProbeComponent = "__lemmego_version_probe"

// Version returns the asset version this instance answers with: the value
// an Inertia request must send in X-Inertia-Version, or be answered 409.
//
// gonertia keeps the version unexported and writes it only into a page, so
// Version renders one, in memory: a partial reload of a component nothing
// serves, asking for a prop nothing shares. That resolves no props, touches
// no template and no renderer, and reports the version the middleware
// compares against rather than a recomputation of it.
func (i *Inertia) Version() string {
	if i == nil || i.inner == nil {
		return ""
	}
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("X-Inertia", "true")
	request.Header.Set("X-Inertia-Partial-Component", versionProbeComponent)
	request.Header.Set("X-Inertia-Partial-Data", versionProbeComponent)
	recorder := httptest.NewRecorder()
	if err := i.inner.Render(recorder, request, versionProbeComponent); err != nil {
		return ""
	}
	var page struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &page); err != nil {
		return ""
	}
	return page.Version
}
