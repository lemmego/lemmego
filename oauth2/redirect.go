package oauth2

import (
	"net"
	"net/url"
	"strings"
)

// matchRedirectURI reports whether a requested redirect is one the client
// registered.
//
// Comparison is exact string equality. Not a prefix, not a subpath, no
// wildcards: every one of those has been the root cause of a real token
// theft, and RFC 9700 section 2.1 says simple string comparison.
//
// The one exception is RFC 8252 section 7.3 loopback redirection, where a
// native application cannot know in advance which ephemeral port it will be
// given. For 127.0.0.1 and [::1] — and localhost, when LoopbackLocalhost is
// set — the port is ignored and everything else still has to match exactly.
func matchRedirectURI(registered []string, requested string) bool {
	return matchRedirectURIWith(registered, requested, false)
}

// matchRedirectURIWith is matchRedirectURI, with "localhost" counted as a
// loopback host when allowLocalhost is set.
func matchRedirectURIWith(registered []string, requested string, allowLocalhost bool) bool {
	for _, candidate := range registered {
		if candidate == requested {
			return true
		}
		if loopbackMatch(candidate, requested, allowLocalhost) {
			return true
		}
	}
	return false
}

// redirectMatches is matchRedirectURI under this server's configuration.
func (s *Server) redirectMatches(registered []string, requested string) bool {
	return matchRedirectURIWith(registered, requested, s.cfg.LoopbackLocalhost)
}

func loopbackMatch(registered, requested string, allowLocalhost bool) bool {
	a, err := url.Parse(registered)
	if err != nil {
		return false
	}
	b, err := url.Parse(requested)
	if err != nil {
		return false
	}
	if !loopbackHost(a, allowLocalhost) || !loopbackHost(b, allowLocalhost) {
		return false
	}
	// Everything but the port must still be identical.
	return a.Scheme == b.Scheme &&
		a.Hostname() == b.Hostname() &&
		a.Path == b.Path &&
		a.RawQuery == b.RawQuery &&
		a.Fragment == b.Fragment
}

// isLoopbackHost reports whether a host is the loopback interface by
// address.
//
// "localhost" is deliberately excluded. RFC 8252 section 8.3 says to use the
// literal addresses, because "localhost" goes through the resolver and can
// be pointed elsewhere by a hosts file or a DNS answer. Config's
// LoopbackLocalhost admits it, through loopbackHost.
func isLoopbackHost(host string) bool {
	if host == "" {
		return false
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// loopbackHost reports whether a parsed URI points at the loopback
// interface: a literal address always, and the name "localhost" when the
// server is configured to trust it.
//
// "localhost" is compared as the whole host, case-insensitively, and only on
// a URI with no userinfo. localhost.evil.example is another machine, and in
// http://localhost@evil.example the host is evil.example.
func loopbackHost(u *url.URL, allowLocalhost bool) bool {
	if u.User != nil {
		return false
	}
	host := u.Hostname()
	if isLoopbackHost(host) {
		return true
	}
	return allowLocalhost && strings.EqualFold(host, "localhost")
}

// ValidateRedirectURI checks whether a URI may be registered.
//
// Registration is where a bad redirect target has to be stopped: once it is
// in the client's list, exact matching will faithfully send tokens to it.
//
// It applies the strict default, under which "localhost" is not a loopback
// host. Server.ValidateRedirectURI applies the server's configuration.
func ValidateRedirectURI(raw string) error {
	return validateRedirectURI(raw, false)
}

func validateRedirectURI(raw string, allowLocalhost bool) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return errorf(ErrCodeInvalidRequest, "the redirect URI is not a valid URI")
	}
	if !parsed.IsAbs() {
		return errorf(ErrCodeInvalidRequest, "the redirect URI must be absolute")
	}
	if parsed.Fragment != "" || strings.Contains(raw, "#") {
		// RFC 6749 section 3.1.2: the endpoint URI must not include a
		// fragment, and the authorization response appends its own.
		return errorf(ErrCodeInvalidRequest, "the redirect URI must not contain a fragment")
	}
	if parsed.User != nil {
		// https://app.example.com@evil.test/cb reads as app.example.com to a
		// human and resolves to evil.test.
		return errorf(ErrCodeInvalidRequest, "the redirect URI must not contain userinfo")
	}
	if parsed.Scheme == "http" && !loopbackHost(parsed, allowLocalhost) {
		return errorf(ErrCodeInvalidRequest,
			"an http redirect URI is only allowed for loopback addresses; use https")
	}

	// A private-use scheme is how a native application receives a redirect
	// without running a server, and RFC 8252 section 7.1 recommends one
	// derived from a domain the application controls — com.example.app:/cb.
	// Such a URI has no host by design.
	if isPrivateUseScheme(parsed.Scheme) {
		return nil
	}
	if parsed.Host == "" {
		return errorf(ErrCodeInvalidRequest, "the redirect URI has no host")
	}
	return nil
}

// ValidateRedirectURI checks whether a URI may be registered with this
// server, under its configuration.
func (s *Server) ValidateRedirectURI(raw string) error {
	return validateRedirectURI(raw, s.cfg.LoopbackLocalhost)
}

// isPrivateUseScheme reports whether a scheme is a reverse-domain name, which
// is what RFC 8252 section 7.1 asks a native application to register. The dot
// is what distinguishes one from a scheme like https or mailto; a scheme
// without one is not private-use and does need a host.
func isPrivateUseScheme(scheme string) bool {
	return scheme != "" && strings.Contains(scheme, ".")
}
