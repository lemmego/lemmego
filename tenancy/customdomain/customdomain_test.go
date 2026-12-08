package customdomain_test

import (
	"context"
	"errors"
	"net"
	"testing"

	"lemmego.org/tenancy/customdomain"
)

type fakeEdge struct {
	host      customdomain.Hostname
	createErr error
	findHost  customdomain.Hostname
	findOK    bool
	findErr   error
	getErr    error
	setErr    error
	creates   int
	gets      []string
	finds     int
	sets      []string
}

func (e *fakeEdge) Create(_ context.Context, name string) (customdomain.Hostname, error) {
	e.creates++
	if e.createErr != nil {
		return customdomain.Hostname{}, e.createErr
	}
	e.host.Name = name
	return e.host, nil
}
func (e *fakeEdge) Get(_ context.Context, id string) (customdomain.Hostname, error) {
	e.gets = append(e.gets, id)
	if e.getErr != nil {
		return customdomain.Hostname{}, e.getErr
	}
	return e.host, nil
}
func (e *fakeEdge) Find(_ context.Context, _ string) (customdomain.Hostname, bool, error) {
	e.finds++
	return e.findHost, e.findOK, e.findErr
}
func (e *fakeEdge) Delete(context.Context, string) error { return nil }
func (e *fakeEdge) SetSSLMethod(_ context.Context, id, method string) (customdomain.Hostname, error) {
	e.sets = append(e.sets, id+":"+method)
	if e.setErr != nil {
		return customdomain.Hostname{}, e.setErr
	}
	e.host.SSLMethod = method
	return e.host, nil
}

type fakeResolver struct {
	name string
	err  error
}

func (r fakeResolver) LookupCNAME(context.Context, string) (string, error) { return r.name, r.err }

func TestSyncCreatesFetchesAndMovesTXTValidationToHTTP(t *testing.T) {
	edge := &fakeEdge{host: customdomain.Hostname{ID: "edge-1", Status: "pending", SSLMethod: "txt"}}
	host, err := customdomain.Sync(context.Background(), edge, "", "portal.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if edge.creates != 1 || len(edge.gets) != 1 || edge.gets[0] != "edge-1" || len(edge.sets) != 1 || edge.sets[0] != "edge-1:http" || host.SSLMethod != "http" {
		t.Fatalf("sync host=%+v edge=%+v", host, edge)
	}
}

func TestSyncUsesKnownIDOrRecoversAPreviouslyCreatedHostname(t *testing.T) {
	t.Run("known ID", func(t *testing.T) {
		edge := &fakeEdge{host: customdomain.Hostname{ID: "kept", SSLMethod: "http"}}
		if _, err := customdomain.Sync(context.Background(), edge, "kept", "portal.example.com"); err != nil {
			t.Fatal(err)
		}
		if edge.creates != 0 || len(edge.gets) != 1 || edge.finds != 0 {
			t.Fatalf("known ID sync used unexpected calls: %+v", edge)
		}
	})
	t.Run("recover existing", func(t *testing.T) {
		edge := &fakeEdge{
			createErr: errors.New("already exists"), findOK: true,
			findHost: customdomain.Hostname{ID: "found"}, host: customdomain.Hostname{ID: "found", SSLMethod: "http"},
		}
		if _, err := customdomain.Sync(context.Background(), edge, "", "portal.example.com"); err != nil {
			t.Fatal(err)
		}
		if edge.finds != 1 || len(edge.gets) != 1 || edge.gets[0] != "found" {
			t.Fatalf("recovery calls = %+v", edge)
		}
	})
	t.Run("not found keeps create error", func(t *testing.T) {
		want := errors.New("create failed")
		edge := &fakeEdge{createErr: want}
		if _, err := customdomain.Sync(context.Background(), edge, "", "portal.example.com"); !errors.Is(err, want) {
			t.Fatalf("Sync error = %v", err)
		}
	})
	t.Run("lookup failure keeps create error", func(t *testing.T) {
		want := errors.New("create failed")
		edge := &fakeEdge{createErr: want, findOK: true, findHost: customdomain.Hostname{ID: "x"}, findErr: errors.New("lookup failed")}
		if _, err := customdomain.Sync(context.Background(), edge, "", "portal.example.com"); !errors.Is(err, want) {
			t.Fatalf("Sync error = %v", err)
		}
	})
}

func TestDNSVerificationAndReadiness(t *testing.T) {
	for _, tc := range []struct {
		name, cname, target string
		want                bool
	}{
		{"normalizes case and terminal dot", "PORTAL.EXAMPLE.COM.", "portal.example.com", true},
		{"mismatch", "other.example.com.", "portal.example.com", false},
	} {
		got, err := customdomain.CNAMEPointsTo(context.Background(), fakeResolver{name: tc.cname}, "portal.example.com", tc.target)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %v, %v", tc.name, got, err)
		}
	}
	for _, dnsErr := range []*net.DNSError{{IsNotFound: true}, {IsTemporary: true}} {
		got, err := customdomain.CNAMEPointsTo(context.Background(), fakeResolver{err: dnsErr}, "portal.example.com", "target.example.com")
		if err != nil || got {
			t.Errorf("unavailable DNS result = %v, %v", got, err)
		}
	}
	wantErr := errors.New("resolver unavailable")
	if _, err := customdomain.CNAMEPointsTo(context.Background(), fakeResolver{err: wantErr}, "portal.example.com", "target.example.com"); !errors.Is(err, wantErr) {
		t.Errorf("unexpected resolver error = %v", err)
	}
	if !customdomain.Ready(true, customdomain.Hostname{Status: "pending"}) {
		t.Error("CNAME-ready hostname without an ownership challenge was rejected")
	}
	if customdomain.Ready(false, customdomain.Hostname{Status: "active"}) || customdomain.Ready(true, customdomain.Hostname{Status: "pending", OwnershipTXTValue: "verify"}) {
		t.Error("hostname became ready without the DNS and edge requirements")
	}
	if !(customdomain.Hostname{Status: customdomain.StatusActive}).Active() || (customdomain.Hostname{Status: "pending", OwnershipTXTValue: "x"}).Active() {
		t.Error("Active does not reflect edge status")
	}
	if !(customdomain.Hostname{Status: "pending", OwnershipTXTValue: "x"}).NeedsOwnershipRecord() || (customdomain.Hostname{Status: customdomain.StatusActive, OwnershipTXTValue: "x"}).NeedsOwnershipRecord() {
		t.Error("ownership requirement does not reflect active status")
	}
}
