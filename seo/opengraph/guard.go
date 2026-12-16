package opengraph

import (
	"fmt"
	"net"
	"net/netip"
	"syscall"

	"lemmego.org/netguard"
)

// allowAddr reports whether a resolved address may be connected to.
//
// It takes a netip.Addr rather than a host name on purpose: a name is not a
// destination, and every interesting bypass of a name-based check works by
// making the name resolve to something other than what was checked. The
// ranges themselves are netguard's, shared with every other outbound guard.
func allowAddr(addr netip.Addr) error {
	if err := netguard.Check(addr); err != nil {
		return fmt.Errorf("%w: %w", ErrBlockedAddress, err)
	}
	return nil
}

// control is installed on the dialer, which is the only place this check is
// worth making.
//
// It runs after the name has been resolved and before the socket connects, so
// what it inspects is the address the connection will actually use. Resolving
// the name separately and checking that instead leaves a window in which the
// second lookup — the one the dialer makes — returns something else: a DNS
// rebind, where a hostname answers with a public address for the check and
// 127.0.0.1 a moment later. Checking here cannot be raced, because there is no
// second lookup.
//
// It also re-runs for every redirect hop, since each one dials again, which is
// the other half: a public URL that 302s to http://169.254.169.254 is the
// ordinary shape of this attack.
func (f *Fetcher) control(network, address string, _ syscall.RawConn) error {
	if f.allowPrivate {
		return nil
	}
	switch network {
	case "tcp4", "tcp6", "tcp":
	default:
		return fmt.Errorf("%w: %q is not a TCP network", ErrBlockedAddress, network)
	}

	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: %q is not an address and port", ErrBlockedAddress, address)
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		// The dialer hands Control a literal address. Anything else means an
		// assumption here is wrong, so refuse rather than guess.
		return fmt.Errorf("%w: %q did not parse as an IP address", ErrBlockedAddress, host)
	}
	return allowAddr(addr)
}
