// Package netguard keeps outbound requests to URLs your users give away from
// your own network: loopback, private and link-local addresses, cloud
// instance metadata and the reserved ranges.
//
// The check runs on the dialer, after the name has resolved, so a hostname
// that answers with a private address, or a redirect that leads to one, is
// refused as surely as a literal 127.0.0.1. Resolving a name and checking it
// separately leaves a window for a DNS rebind: the dialer's own lookup can
// answer differently a moment later.
package netguard

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// ErrForbiddenAddress is returned, wrapped, for a destination that is
// private, local or reserved.
var ErrForbiddenAddress = errors.New("netguard: the address is private, local or reserved")

// ErrInvalidURL is returned for a URL that is not absolute http(s), or is
// http when only https is allowed.
var ErrInvalidURL = errors.New("netguard: the URL must be an absolute https URL")

// Reserved ranges the net/netip predicates don't cover.
//
// The link-local range is the one worth naming, and Check refuses it by
// predicate: 169.254.169.254 is the instance metadata endpoint on AWS, GCP,
// Azure and DigitalOcean, and reading it returns credentials.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "this network"
	netip.MustParsePrefix("100.64.0.0/10"),   // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, includes 255.255.255.255
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64, which maps straight onto IPv4
	netip.MustParsePrefix("64:ff9b:1::/48"),  // local-use NAT64
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
}

// Check reports whether a resolved address may be connected to: nil, or an
// error wrapping ErrForbiddenAddress that says why not.
func Check(addr netip.Addr) error {
	// ::ffff:127.0.0.1 is loopback, and every predicate below answers false
	// for it in its mapped form.
	addr = addr.Unmap()
	if !addr.IsValid() {
		return fmt.Errorf("%w: the address is not valid", ErrForbiddenAddress)
	}
	switch {
	case addr.IsLoopback():
		return fmt.Errorf("%w: %s is loopback", ErrForbiddenAddress, addr)
	case addr.IsPrivate():
		// 10/8, 172.16/12, 192.168/16 and IPv6 unique-local fc00::/7.
		return fmt.Errorf("%w: %s is a private address", ErrForbiddenAddress, addr)
	case addr.IsLinkLocalUnicast(), addr.IsLinkLocalMulticast():
		return fmt.Errorf("%w: %s is link-local, where cloud instance metadata lives", ErrForbiddenAddress, addr)
	case addr.IsUnspecified():
		return fmt.Errorf("%w: %s is the unspecified address", ErrForbiddenAddress, addr)
	case addr.IsMulticast(), addr.IsInterfaceLocalMulticast():
		return fmt.Errorf("%w: %s is multicast", ErrForbiddenAddress, addr)
	}
	for _, prefix := range reserved {
		if prefix.Contains(addr) {
			return fmt.Errorf("%w: %s is inside the reserved range %s", ErrForbiddenAddress, addr, prefix)
		}
	}
	return nil
}

// Control is a net.Dialer Control function that refuses a forbidden address.
// The dialer hands it the literal address it is about to connect to, after
// DNS, and calls it again for every redirect hop, since each one dials.
func Control(network, address string, _ syscall.RawConn) error {
	switch network {
	case "tcp4", "tcp6", "tcp":
	default:
		return fmt.Errorf("%w: %q is not a TCP network", ErrForbiddenAddress, network)
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: %q is not an address and port", ErrForbiddenAddress, address)
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		// The dialer passes a literal address. Anything else means an
		// assumption here is wrong, so refuse rather than guess.
		return fmt.Errorf("%w: %q did not parse as an IP address", ErrForbiddenAddress, host)
	}
	return Check(addr)
}

// Options shape a guarded client.
type Options struct {
	// AllowHTTP permits plain http URLs. Leave it off in production.
	AllowHTTP bool
	// AllowPrivateNetworks turns the address check off. For tests and local
	// development only.
	AllowPrivateNetworks bool
	// DialTimeout bounds connecting and the TLS handshake. 10s when zero.
	DialTimeout time.Duration
	// ResponseHeaderTimeout bounds the wait for a response's headers. Zero
	// waits as long as the request's context allows, which a server that
	// answers only once its work is done needs.
	ResponseHeaderTimeout time.Duration
	// Timeout bounds each whole request, body included. Zero leaves it to
	// the request's context, which a streamed response needs.
	Timeout time.Duration
}

// CheckURL checks a URL as a user enters it: absolute, http(s), https
// unless AllowHTTP, and naming no forbidden address outright. A name that
// resolves to one is caught when a guarded client connects, since DNS can
// change after this check.
func CheckURL(raw string, opts Options) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return ErrInvalidURL
	}
	if u.Scheme == "http" && !opts.AllowHTTP {
		return ErrInvalidURL
	}
	if opts.AllowPrivateNetworks {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return fmt.Errorf("%w: %s is local", ErrForbiddenAddress, host)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return Check(addr)
	}
	return nil
}

// Client is an HTTP client whose every connection is checked. It ignores
// proxies from the environment, since a proxy would dial the private address
// on its behalf, and follows a redirect only within the request's own origin
// and scheme rules, at most five times.
func Client(opts Options) *http.Client {
	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}
	dialer := &net.Dialer{Timeout: dialTimeout}
	if !opts.AllowPrivateNetworks {
		dialer.Control = Control
	}
	transport := &http.Transport{
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   dialTimeout,
		ResponseHeaderTimeout: opts.ResponseHeaderTimeout,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		Proxy:                 nil,
	}
	return &http.Client{
		Timeout:   opts.Timeout,
		Transport: transport,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("netguard: stopped after 5 redirects")
			}
			first := via[0].URL
			if next.URL.Host != first.Host || (next.URL.Scheme != first.Scheme && !(first.Scheme == "http" && next.URL.Scheme == "https")) {
				return http.ErrUseLastResponse
			}
			if next.URL.Scheme == "http" && !opts.AllowHTTP {
				return ErrInvalidURL
			}
			return nil
		},
	}
}
