package provider

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"lemmego.org/orm"
	"lemmego.org/tenancy"
	"lemmego.org/tenancy/hostname"
)

func TestProviderRequiresItsDeploymentDomainRegistryAndDatabase(t *testing.T) {
	provider := &Provider{}
	if err := provider.Provide(nil); err == nil {
		t.Fatal("Provide() accepted a missing app domain")
	}
	provider.Config.Hostnames.AppDomain = "example.test"
	if err := provider.Provide(nil); err == nil {
		t.Fatal("Provide() accepted a missing tenant registry")
	}
	provider.Registry = fakeRegistry{}
	if err := provider.Provide(nil); err == nil {
		t.Fatal("Provide() accepted a missing ORM database")
	}

	provider.DB = orm.Open(nil, orm.SQLite())
	provider.RequireEnforcement = true
	if err := provider.Provide(nil); err == nil || !strings.Contains(err.Error(), "RequireEnforcement") {
		t.Fatalf("Provide() with a database lacking tenant enforcement = %v", err)
	}
}

func TestRequestContextAccessorsDistinguishMissingValues(t *testing.T) {
	ctx := context.Background()
	if _, ok := Identified(ctx); ok {
		t.Fatal("Identified() found a value on an empty context")
	}
	if _, ok := Selected(ctx); ok {
		t.Fatal("Selected() found a value on an empty context")
	}
	if _, ok := SurfaceOf(ctx); ok {
		t.Fatal("SurfaceOf() found a value on an empty context")
	}
	if _, ok := Current(ctx); ok {
		t.Fatal("Current() found a value on an empty context")
	}
	if _, ok := Tx(ctx); ok {
		t.Fatal("Tx() found a value on an empty context")
	}

	identification := tenancy.Identification{Surface: hostname.SurfaceConsole}
	tenant := tenancy.Tenant{ID: "tenant-1", Slug: "acme"}
	binding := tenancy.Binding{Tenant: tenant}
	tx := &orm.Tx{}
	ctx = context.WithValue(ctx, keyIdentification, identification)
	ctx = context.WithValue(ctx, keySelected, tenant)
	ctx = context.WithValue(ctx, keyBinding, binding)
	ctx = context.WithValue(ctx, keyTx, tx)

	if got, ok := Identified(ctx); !ok || got.Surface != hostname.SurfaceConsole {
		t.Fatalf("Identified() = %+v, %v", got, ok)
	}
	if got, ok := Selected(ctx); !ok || got.ID != tenant.ID {
		t.Fatalf("Selected() = %+v, %v", got, ok)
	}
	if got, ok := SurfaceOf(ctx); !ok || got != hostname.SurfaceConsole {
		t.Fatalf("SurfaceOf() = %v, %v", got, ok)
	}
	if got, ok := Current(ctx); !ok || got.ID != tenant.ID {
		t.Fatalf("Current() = %+v, %v", got, ok)
	}
	if got, ok := Tx(ctx); !ok || got != tx {
		t.Fatalf("Tx() = %p, %v, want %p", got, ok, tx)
	}
}

func TestReadOnlyOptionsOnlyMarksSafeMethodsReadOnly(t *testing.T) {
	if got := readOnlyOptions(false); got != nil {
		t.Fatalf("write options = %+v, want nil", got)
	}
	if got := readOnlyOptions(true); got == nil || !got.ReadOnly {
		t.Fatalf("read options = %+v, want ReadOnly", got)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodOptions} {
		if readOnlyOptions(method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions) == nil {
			t.Errorf("%s did not receive read-only options", method)
		}
	}
}
