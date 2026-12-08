// Package customdomain brings a tenant's own hostname — feedback.acme.com —
// onto the application: it registers the hostname with whatever terminates
// TLS for it, and checks that the hostname's DNS points at the application.
//
// It holds no records. Which tenant owns which hostname, and whether it has
// been verified, belongs to the application's own schema; the tenancy
// provider's HostResolver reads it from there. This package answers the two
// questions that schema cannot: what the edge thinks of the hostname, and
// where its DNS points.
package customdomain

import (
	"context"
	"errors"
	"net"
	"strings"
)

// StatusActive is the edge status of a hostname that is serving traffic.
const StatusActive = "active"

// ErrNotFound reports a hostname the edge does not know.
var ErrNotFound = errors.New("customdomain: hostname not found")

// Hostname is the edge's view of one custom hostname.
type Hostname struct {
	ID     string
	Name   string
	Status string

	// OwnershipTXTName and OwnershipTXTValue are the TXT record the edge
	// wants published before it will activate the hostname. Both are empty
	// once it is active, or when the edge did not ask for one.
	OwnershipTXTName  string
	OwnershipTXTValue string

	// SSLMethod is how the edge validates the certificate: "http" or "txt".
	SSLMethod string
}

// Active reports whether the edge is serving the hostname.
func (h Hostname) Active() bool { return h.Status == StatusActive }

// NeedsOwnershipRecord reports whether the edge is still waiting on a TXT record.
func (h Hostname) NeedsOwnershipRecord() bool { return !h.Active() && h.OwnershipTXTValue != "" }

// Edge registers hostnames with whatever terminates TLS for them, such as
// Cloudflare for SaaS. Implementations return ErrNotFound for an unknown ID.
type Edge interface {
	Create(ctx context.Context, name string) (Hostname, error)
	Get(ctx context.Context, id string) (Hostname, error)
	// Find looks a hostname up by name, for one registered by an earlier
	// attempt whose ID was never recorded.
	Find(ctx context.Context, name string) (Hostname, bool, error)
	Delete(ctx context.Context, id string) error
	SetSSLMethod(ctx context.Context, id, method string) (Hostname, error)
}

// Sync registers name with the edge if id is empty, and returns the edge's
// current view of it.
//
// A certificate validated by TXT needs the customer to publish a second
// record; one validated over HTTP needs nothing beyond the CNAME they already
// added. Sync moves a hostname from TXT to HTTP whenever it finds one, so a
// customer only ever configures the CNAME.
func Sync(ctx context.Context, edge Edge, id, name string) (Hostname, error) {
	host, err := register(ctx, edge, id, name)
	if err != nil {
		return Hostname{}, err
	}
	if host.SSLMethod != "txt" {
		return host, nil
	}
	return edge.SetSSLMethod(ctx, host.ID, "http")
}

func register(ctx context.Context, edge Edge, id, name string) (Hostname, error) {
	if id != "" {
		return edge.Get(ctx, id)
	}
	host, err := edge.Create(ctx, name)
	if err == nil {
		return edge.Get(ctx, host.ID)
	}
	// Creating fails when an earlier attempt registered it already.
	existing, found, findErr := edge.Find(ctx, name)
	if findErr != nil || !found {
		return Hostname{}, err
	}
	return edge.Get(ctx, existing.ID)
}

// Resolver is the part of *net.Resolver that CNAMEPointsTo needs.
type Resolver interface {
	LookupCNAME(ctx context.Context, host string) (string, error)
}

// CNAMEPointsTo reports whether host's canonical name is target. A host with
// no CNAME, or one that does not resolve, is simply not pointed at target:
// that is the answer, not an error. Pass nil to use net.DefaultResolver.
func CNAMEPointsTo(ctx context.Context, resolver Resolver, host, target string) (bool, error) {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	canonical, err := resolver.LookupCNAME(ctx, host)
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && (dnsErr.IsNotFound || dnsErr.IsTemporary) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return normalize(canonical) == normalize(target), nil
}

func normalize(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
}

// Ready reports whether a hostname may be marked verified: its CNAME points
// at the application, and the edge is not still waiting on an ownership
// record it asked for.
func Ready(cnameOK bool, host Hostname) bool {
	return cnameOK && !host.NeedsOwnershipRecord()
}
