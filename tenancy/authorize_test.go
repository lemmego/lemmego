package tenancy

import (
	"context"
	"errors"
	"testing"
)

// A registry over two tenants. ada belongs to acme only.
type fakeRegistry struct {
	tenants []Tenant
	members map[string][]string // tenant id -> principal keys
	lookups int
}

func newFakeRegistry() *fakeRegistry {
	return &fakeRegistry{
		tenants: []Tenant{
			{ID: "11111111-1111-1111-1111-111111111111", Slug: "acme", Name: "Acme", Status: StatusActive},
			{ID: "22222222-2222-2222-2222-222222222222", Slug: "globex", Name: "Globex", Status: StatusActive},
			{ID: "33333333-3333-3333-3333-333333333333", Slug: "dormant", Name: "Dormant", Status: StatusSuspended},
		},
		members: map[string][]string{
			"11111111-1111-1111-1111-111111111111": {"ada"},
			"22222222-2222-2222-2222-222222222222": {"grace"},
		},
	}
}

func (f *fakeRegistry) Lookup(_ context.Context, id Identifier) (Tenant, error) {
	f.lookups++
	for _, w := range f.tenants {
		if (id.Kind == KindSlug && w.Slug == id.Value) || (id.Kind == KindID && w.ID == id.Value) {
			return w, nil
		}
	}
	return Tenant{}, ErrNoTenant
}

func (f *fakeRegistry) IsMember(_ context.Context, tenantID string, p Principal) (bool, error) {
	for _, key := range f.members[tenantID] {
		if key == p.PrincipalKey() {
			return true, nil
		}
	}
	return false, nil
}

type user string

func (u user) PrincipalKind() string { return "user" }
func (u user) PrincipalKey() string  { return string(u) }

func headerIdent(value string, kind Kind) Identification {
	return Identification{Tenant: Identifier{Kind: kind, Value: value, Source: SourceHeader}}
}

// THE test. A header is a string from the internet; membership is what makes
// it safe.
func TestAHeaderNamingAnotherTenantIsRefused(t *testing.T) {
	reg := newFakeRegistry()

	// ada is a member of acme. She asks for globex by slug, and by uuid.
	for name, ident := range map[string]Identification{
		"by slug": headerIdent("globex", KindSlug),
		"by uuid": headerIdent("22222222-2222-2222-2222-222222222222", KindID),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Authorize(context.Background(), reg, ident, user("ada"))
			if !errors.Is(err, ErrNoTenant) {
				t.Fatalf("want ErrNoTenant, got %v", err)
			}
		})
	}
}

// And the refusal must be indistinguishable from "no such tenant", or the
// error is an oracle for which companies are customers.
func TestARefusalLooksTheSameAsANonexistentTenant(t *testing.T) {
	reg := newFakeRegistry()
	ctx := context.Background()

	_, notMine := Authorize(ctx, reg, headerIdent("globex", KindSlug), user("ada"))
	_, notReal := Authorize(ctx, reg, headerIdent("nosuchco", KindSlug), user("ada"))

	if notMine == nil || notReal == nil {
		t.Fatal("both must be refused")
	}
	if notMine.Error() != notReal.Error() {
		t.Fatalf("the errors differ, which enumerates the tenant list:\n  not mine: %v\n  not real: %v",
			notMine, notReal)
	}
}

func TestAMemberIsBoundToTheTenantTheRegistryResolved(t *testing.T) {
	reg := newFakeRegistry()
	binding, err := Authorize(context.Background(), reg, headerIdent("acme", KindSlug), user("ada"))
	if err != nil {
		t.Fatal(err)
	}
	// The binding carries the resolved uuid, not the string from the header.
	if binding.Tenant.ID != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("binding = %+v", binding)
	}
	if binding.Source != SourceHeader {
		t.Fatalf("source = %v, want header so the cache keys it separately", binding.Source)
	}
}

// A header with nobody authenticated behind it is just a string.
func TestAHeaderNamedTenantNeedsAPrincipal(t *testing.T) {
	reg := newFakeRegistry()
	_, err := Authorize(context.Background(), reg, headerIdent("acme", KindSlug), nil)
	if !errors.Is(err, ErrNoPrincipal) {
		t.Fatalf("want ErrNoPrincipal, got %v", err)
	}
}

// But a host-named tenant resolves for an anonymous visitor, who has to be
// able to reach the sign-in page.
func TestAHostNamedTenantResolvesForAnAnonymousVisitor(t *testing.T) {
	reg := newFakeRegistry()
	ident := Identification{Tenant: Identifier{Kind: KindSlug, Value: "acme", Source: SourceHost}}
	binding, err := Authorize(context.Background(), reg, ident, nil)
	if err != nil {
		t.Fatal(err)
	}
	if binding.Tenant.Slug != "acme" {
		t.Fatalf("binding = %+v", binding)
	}
}

func TestASuspendedTenantDoesNotServe(t *testing.T) {
	reg := newFakeRegistry()
	ident := Identification{Tenant: Identifier{Kind: KindSlug, Value: "dormant", Source: SourceHost}}
	_, err := Authorize(context.Background(), reg, ident, nil)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("want ErrUnavailable, got %v", err)
	}
}

// A delinquent tenant still signs in; billing redirects it later. If this
// ever returns ErrUnavailable, an unpaid customer cannot reach the page that
// takes their money.
func TestADelinquentTenantStillServes(t *testing.T) {
	if !StatusDelinquent.Serves() {
		t.Fatal("a delinquent tenant must still serve, or it cannot reach its billing page")
	}
	if StatusSuspended.Serves() || StatusArchived.Serves() {
		t.Fatal("suspended and archived must not serve")
	}
}

// The deferred uuid comparison from Identify is settled here, and a
// contradiction is refused rather than resolved in anyone's favour.
func TestAContradictoryIDHeaderIsRefused(t *testing.T) {
	reg := newFakeRegistry()
	ident := Identification{Tenant: Identifier{
		Kind:          KindSlug,
		Value:         "acme",
		Source:        SourceHost,
		MustAgreeWith: "22222222-2222-2222-2222-222222222222", // globex
	}}
	if _, err := Authorize(context.Background(), reg, ident, user("ada")); !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("want ErrAmbiguous, got %v", err)
	}

	// Agreement passes.
	ident.Tenant.MustAgreeWith = "11111111-1111-1111-1111-111111111111"
	if _, err := Authorize(context.Background(), reg, ident, user("ada")); err != nil {
		t.Fatalf("agreement should pass: %v", err)
	}
}

func TestNamingNoTenantIsRefused(t *testing.T) {
	reg := newFakeRegistry()
	if _, err := Authorize(context.Background(), reg, Identification{}, user("ada")); !errors.Is(err, ErrNoTenant) {
		t.Fatalf("want ErrNoTenant, got %v", err)
	}
}

// Select refuses a tenant that does not serve, whether it is named by its
// host or by a header, by slug or by id — so a route that runs on a Select
// alone cannot serve an archived tenant.
func TestSelectRefusesATenantThatDoesNotServe(t *testing.T) {
	reg := newFakeRegistry()
	reg.tenants = append(reg.tenants,
		Tenant{ID: "44444444-4444-4444-4444-444444444444", Slug: "gone", Status: StatusArchived})
	for name, ident := range map[string]Identification{
		"suspended, by host":   {Tenant: Identifier{Kind: KindSlug, Value: "dormant", Source: SourceHost}},
		"archived, by host":    {Tenant: Identifier{Kind: KindSlug, Value: "gone", Source: SourceHost}},
		"suspended, by header": headerIdent("33333333-3333-3333-3333-333333333333", KindID),
		"archived, by header":  headerIdent("gone", KindSlug),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Select(context.Background(), reg, ident); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("Select = %v, want ErrUnavailable", err)
			}
			tenant, err := SelectAnyStatus(context.Background(), reg, ident)
			if err != nil || tenant.Status.Serves() {
				t.Fatalf("SelectAnyStatus = %+v, %v; want the tenant whatever its state", tenant, err)
			}
		})
	}
}

// And it selects every state that serves: delinquent, so an unpaid customer
// reaches the page that takes their money, and provisioning.
func TestSelectServesEveryStateThatServes(t *testing.T) {
	for _, status := range []Status{StatusActive, StatusDelinquent, StatusProvisioning} {
		t.Run(string(status), func(t *testing.T) {
			reg := newFakeRegistry()
			reg.tenants[0].Status = status
			ident := Identification{Tenant: Identifier{Kind: KindSlug, Value: "acme", Source: SourceHost}}
			if tenant, err := Select(context.Background(), reg, ident); err != nil || tenant.Slug != "acme" {
				t.Fatalf("Select = %+v, %v", tenant, err)
			}
		})
	}
}

// ConfirmAnyStatus skips the lifecycle check and nothing else: a member of
// a suspended tenant is bound, a non-member is refused as for any tenant.
func TestConfirmAnyStatusStillRequiresMembership(t *testing.T) {
	reg := newFakeRegistry()
	reg.members["33333333-3333-3333-3333-333333333333"] = []string{"ada"}
	ident := headerIdent("dormant", KindSlug)
	ctx := context.Background()

	dormant, err := SelectAnyStatus(ctx, reg, ident)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Confirm(ctx, reg, dormant, ident, user("ada")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Confirm = %v, want ErrUnavailable", err)
	}
	binding, err := ConfirmAnyStatus(ctx, reg, dormant, ident, user("ada"))
	if err != nil || binding.Tenant.ID != dormant.ID {
		t.Fatalf("ConfirmAnyStatus for a member = %+v, %v", binding, err)
	}
	if _, err := ConfirmAnyStatus(ctx, reg, dormant, ident, user("grace")); !errors.Is(err, ErrNoTenant) {
		t.Fatalf("ConfirmAnyStatus for a non-member = %v, want ErrNoTenant", err)
	}
	if _, err := ConfirmAnyStatus(ctx, reg, dormant, ident, nil); !errors.Is(err, ErrNoPrincipal) {
		t.Fatalf("ConfirmAnyStatus for a header with nobody = %v, want ErrNoPrincipal", err)
	}
}
