package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lemmego.org/tenancy"
)

// A tenant whose Status does not serve — suspended, archived — is refused at
// resolution on every path that names it, with the same 404 as a tenant that
// does not exist; AdmitUnavailable is the one way past that.

const (
	acmeID    = "11111111-1111-1111-1111-111111111111"
	dormantID = "33333333-3333-3333-3333-333333333333"
	goneID    = "44444444-4444-4444-4444-444444444444"
)

// lifecycleRegistry knows tenants in every state, by slug and by id, and
// one member, ada, of each.
type lifecycleRegistry struct{ tenants []tenancy.Tenant }

func newLifecycleRegistry() *lifecycleRegistry {
	return &lifecycleRegistry{tenants: []tenancy.Tenant{
		{ID: acmeID, Slug: "acme", Status: tenancy.StatusActive},
		{ID: "22222222-2222-2222-2222-222222222222", Slug: "unpaid", Status: tenancy.StatusDelinquent},
		{ID: "55555555-5555-5555-5555-555555555555", Slug: "fresh", Status: tenancy.StatusProvisioning},
		{ID: dormantID, Slug: "dormant", Status: tenancy.StatusSuspended},
		{ID: goneID, Slug: "gone", Status: tenancy.StatusArchived},
	}}
}

func (r *lifecycleRegistry) Lookup(_ context.Context, id tenancy.Identifier) (tenancy.Tenant, error) {
	for _, tenant := range r.tenants {
		if (id.Kind == tenancy.KindSlug && tenant.Slug == strings.ToLower(id.Value)) ||
			(id.Kind == tenancy.KindID && tenant.ID == id.Value) {
			return tenant, nil
		}
	}
	return tenancy.Tenant{}, tenancy.ErrNoTenant
}

func (r *lifecycleRegistry) IsMember(_ context.Context, _ string, principal tenancy.Principal) (bool, error) {
	return principal.PrincipalKey() == "ada", nil
}

type member string

func (m member) PrincipalKind() string { return "user" }
func (m member) PrincipalKey() string  { return string(m) }

func lifecycleProvider() *Provider {
	p := testProvider()
	p.Registry = newLifecycleRegistry()
	p.HostResolver = func(_ context.Context, host string) (tenancy.HostResolution, bool, error) {
		slug, ok := strings.CutPrefix(host, "feedback.")
		if !ok || !strings.HasSuffix(slug, ".example.com") {
			return tenancy.HostResolution{}, false, nil
		}
		return tenancy.HostResolution{TenantSlug: strings.TrimSuffix(slug, ".example.com"), Kind: "portal"}, true, nil
	}
	return p
}

// resolveAt runs a request through resolve and reports what the handler
// selected, if it ran at all.
func resolveAt(t *testing.T, p *Provider, host, path string) (code int, selected tenancy.Tenant, ran bool) {
	t.Helper()
	recorder, selected, ran := resolveRecorded(t, p, host, path)
	return recorder.Code, selected, ran
}

func resolveRecorded(t *testing.T, p *Provider, host, path string) (recorder *httptest.ResponseRecorder, selected tenancy.Tenant, ran bool) {
	t.Helper()
	handler := p.resolve()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ran = true
		selected, _ = Selected(r.Context())
		w.WriteHeader(http.StatusOK)
	}))
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Host = host
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder, selected, ran
}

// The host path, a subdomain or a verified custom domain: a tenant that
// does not serve answers exactly as a host that names no tenant does.
func TestResolveRefusesATenantThatDoesNotServe(t *testing.T) {
	p := lifecycleProvider()
	missing, _, _ := resolveRecorded(t, p, "nosuch.example.localhost", "/")

	for _, host := range []string{
		"dormant.example.localhost", "gone.example.localhost",
		"feedback.dormant.example.com", "feedback.gone.example.com",
	} {
		t.Run(host, func(t *testing.T) {
			recorder, _, ran := resolveRecorded(t, p, host, "/")
			if ran {
				t.Fatal("the handler ran for a tenant that does not serve")
			}
			if recorder.Code != http.StatusNotFound || recorder.Code != missing.Code ||
				recorder.Body.String() != missing.Body.String() {
				t.Fatalf("answered %d %q, want the %d %q of a missing tenant",
					recorder.Code, recorder.Body.String(), missing.Code, missing.Body.String())
			}
		})
	}
}

func TestResolveServesEveryStateThatServes(t *testing.T) {
	p := lifecycleProvider()
	for _, host := range []string{
		"acme.example.localhost", "unpaid.example.localhost", "fresh.example.localhost",
		"feedback.acme.example.com", "feedback.unpaid.example.com",
	} {
		t.Run(host, func(t *testing.T) {
			code, selected, ran := resolveAt(t, p, host, "/")
			if code != http.StatusOK || !ran || selected.ID == "" {
				t.Fatalf("status %d, ran %v, selected %+v", code, ran, selected)
			}
		})
	}
}

// The opt-in: AdmitUnavailable lets the routes it names reach a tenant that
// does not serve, and no others.
func TestAdmitUnavailableLetsTheRoutesItNamesThrough(t *testing.T) {
	p := lifecycleProvider()
	var asked []string
	p.AdmitUnavailable = func(r *http.Request, tenant tenancy.Tenant) bool {
		asked = append(asked, tenant.Slug)
		return r.URL.Path == "/reactivate"
	}

	code, selected, ran := resolveAt(t, p, "dormant.example.localhost", "/reactivate")
	if code != http.StatusOK || !ran || selected.ID != dormantID {
		t.Fatalf("admitted route: status %d, ran %v, selected %+v", code, ran, selected)
	}
	if code, _, ran := resolveAt(t, p, "feedback.gone.example.com", "/reactivate"); code != http.StatusOK || !ran {
		t.Fatalf("admitted route on a custom domain: status %d, ran %v", code, ran)
	}
	if code, _, ran := resolveAt(t, p, "dormant.example.localhost", "/"); code != http.StatusNotFound || ran {
		t.Fatalf("a route it does not admit: status %d, ran %v", code, ran)
	}

	// It is asked about a tenant that does not serve, and only about one.
	asked = nil
	resolveAt(t, p, "acme.example.localhost", "/reactivate")
	if len(asked) != 0 {
		t.Fatalf("AdmitUnavailable was asked about %v, which serve", asked)
	}
}

// bindRequest is a request that resolve has run on, as Scoped sees it.
func bindRequest(t *testing.T, p *Provider, host, path string, headers map[string]string) (*http.Request, tenancy.Identification) {
	t.Helper()
	var seen *http.Request
	handler := p.resolve()(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen = r }))
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Host = host
	for k, v := range headers {
		request.Header.Set(k, v)
	}
	handler.ServeHTTP(httptest.NewRecorder(), request)
	if seen == nil {
		t.Fatalf("resolve refused %s%s", host, path)
	}
	identification, _ := Identified(seen.Context())
	return seen, identification
}

// The header path, which resolve leaves to Scoped: a tenant that does not
// serve is refused there with the 404 a missing tenant gets — for a member
// and a non-member alike, so it is not an oracle either.
func TestScopedRefusesAHeaderNamedTenantThatDoesNotServe(t *testing.T) {
	p := lifecycleProvider()
	for name, header := range map[string]map[string]string{
		"suspended, by slug": {tenancy.DefaultSlugHeader: "dormant"},
		"archived, by id":    {tenancy.DefaultIDHeader: goneID},
	} {
		for _, who := range []member{"ada", "eve"} {
			t.Run(name+", "+string(who), func(t *testing.T) {
				r, identification := bindRequest(t, p, "app.example.localhost", "/account", header)
				_, err := p.bind(r, identification, who)
				if !errors.Is(err, tenancy.ErrUnavailable) {
					t.Fatalf("bind = %v, want ErrUnavailable", err)
				}
				if got := refusal(err); got != http.StatusNotFound {
					t.Fatalf("Scoped answers %d, want 404", got)
				}
			})
		}
	}

	r, identification := bindRequest(t, p, "app.example.localhost", "/account",
		map[string]string{tenancy.DefaultSlugHeader: "unpaid"})
	if binding, err := p.bind(r, identification, member("ada")); err != nil || binding.Tenant.Slug != "unpaid" {
		t.Fatalf("a delinquent tenant by header: %+v, %v", binding, err)
	}
}

func TestScopedConfirmsAnAdmittedTenant(t *testing.T) {
	p := lifecycleProvider()
	p.AdmitUnavailable = func(r *http.Request, _ tenancy.Tenant) bool { return r.URL.Path == "/reactivate" }

	// From the host, selected by resolve.
	r, identification := bindRequest(t, p, "dormant.example.localhost", "/reactivate", nil)
	binding, err := p.bind(r, identification, member("ada"))
	if err != nil || binding.Tenant.ID != dormantID {
		t.Fatalf("an admitted host: %+v, %v", binding, err)
	}
	if _, err := p.bind(r, identification, member("eve")); !errors.Is(err, tenancy.ErrNoTenant) {
		t.Fatalf("a non-member on an admitted host = %v, want ErrNoTenant", err)
	}

	// From a header, selected by Scoped.
	r, identification = bindRequest(t, p, "app.example.localhost", "/reactivate",
		map[string]string{tenancy.DefaultIDHeader: goneID})
	if binding, err := p.bind(r, identification, member("ada")); err != nil || binding.Tenant.ID != goneID {
		t.Fatalf("an admitted header: %+v, %v", binding, err)
	}
	r, identification = bindRequest(t, p, "app.example.localhost", "/account",
		map[string]string{tenancy.DefaultIDHeader: goneID})
	if _, err := p.bind(r, identification, member("ada")); !errors.Is(err, tenancy.ErrUnavailable) {
		t.Fatalf("a header on a route it does not admit = %v, want ErrUnavailable", err)
	}
}

func TestRefusalStatuses(t *testing.T) {
	for err, want := range map[error]int{
		tenancy.ErrNoTenant:              http.StatusNotFound,
		tenancy.ErrUnavailable:           http.StatusNotFound,
		tenancy.ErrNoPrincipal:           http.StatusUnauthorized,
		tenancy.ErrAmbiguous:             http.StatusBadRequest,
		errors.New("connection refused"): http.StatusInternalServerError,
	} {
		if got := refusal(err); got != want {
			t.Errorf("refusal(%v) = %d, want %d", err, got, want)
		}
	}
}
