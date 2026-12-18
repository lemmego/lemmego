package oauth2

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// ProtectedResource is an RFC 9728 protected resource metadata document: what
// a resource server tells a client that arrived without a token, so it can
// find the authorization server to get one from.
type ProtectedResource struct {
	// Resource is the resource identifier, the URL a token's audience
	// names. RFC 9728 requires it, so it is always rendered.
	Resource string `json:"resource"`

	// AuthorizationServers lists the issuers that issue tokens for this
	// resource. A client fetches each issuer's RFC 8414 metadata from it.
	AuthorizationServers []string `json:"authorization_servers,omitempty"`

	ScopesSupported []string `json:"scopes_supported,omitempty"`

	// BearerMethodsSupported is how a token may be presented; this package
	// reads only the Authorization header, which is "header".
	BearerMethodsSupported []string `json:"bearer_methods_supported,omitempty"`

	ResourceName          string `json:"resource_name,omitempty"`
	ResourceDocumentation string `json:"resource_documentation,omitempty"`
}

// ProtectedResourceWellKnown is the RFC 9728 well-known path segment.
const ProtectedResourceWellKnown = "/.well-known/oauth-protected-resource"

// ProtectedResourceHandler serves an RFC 9728 metadata document.
//
// describe is asked per request, so one handler can describe a resource per
// tenant host. It runs under the request's issuer — IssuerFrom on the
// request's context returns it — and returning false answers 404, as does a
// host the IssuerResolver refuses.
//
// Mount it at the path ProtectedResourceMetadataURL derives from the
// resource, which for https://example.com/mcp is
// /.well-known/oauth-protected-resource/mcp. Like the server's own discovery
// document it is public, readable from any origin and cacheable, though for
// five minutes rather than an hour, since it is the application's
// description rather than the server's and is likelier to change.
func (p *Provider) ProtectedResourceHandler(describe func(r *http.Request) (*ProtectedResource, bool)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
		w.Header().Set("Access-Control-Max-Age", "86400")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			methodNotAllowed(w, http.MethodGet, http.MethodHead)
			return
		}

		if server := p.Server(); server != nil {
			bound, ok := server.resolveIssuer(r)
			if !ok {
				http.NotFound(w, r)
				return
			}
			r = bound
		}

		document, ok := describe(r)
		if !ok || document == nil {
			http.NotFound(w, r)
			return
		}
		body, err := json.Marshal(document)
		if err != nil {
			writeError(w, errorf(ErrCodeServerError, "could not render the metadata").WithCause(err))
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
	})
}

// ProtectedResourceMetadataURL is where RFC 9728 section 3.1 puts the
// metadata for a resource: the well-known segment goes between the host and
// the path, so https://example.com/mcp is described at
// https://example.com/.well-known/oauth-protected-resource/mcp, and
// https://example.com at https://example.com/.well-known/oauth-protected-resource.
//
// It returns "" for a resource that is not an absolute URL.
func ProtectedResourceMetadataURL(resource string) string {
	target, err := url.Parse(resource)
	if err != nil || !target.IsAbs() || target.Host == "" {
		return ""
	}
	path := target.EscapedPath()
	// The terminating slash after the host is removed before inserting, so
	// https://example.com/ and https://example.com share one document.
	if path == "/" {
		path = ""
	}
	out := target.Scheme + "://" + target.Host + ProtectedResourceWellKnown + path
	if target.RawQuery != "" {
		out += "?" + target.RawQuery
	}
	return out
}

// bearerChallenge renders an RFC 6750 WWW-Authenticate value from name and
// value pairs, leaving out the empty ones.
//
// Each value is a quoted-string, so a quote or a backslash in it is escaped
// rather than allowed to end the parameter early, and a control character —
// which no header may carry — becomes a space.
func bearerChallenge(params ...string) string {
	var b strings.Builder
	b.WriteString("Bearer")
	first := true
	for i := 0; i+1 < len(params); i += 2 {
		if params[i+1] == "" {
			continue
		}
		if first {
			b.WriteByte(' ')
			first = false
		} else {
			b.WriteString(", ")
		}
		b.WriteString(params[i])
		b.WriteString(`="`)
		b.WriteString(quoteChallengeValue(params[i+1]))
		b.WriteByte('"')
	}
	return b.String()
}

func quoteChallengeValue(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
