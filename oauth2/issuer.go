package oauth2

import (
	"context"
	"net/http"
	"strings"

	"lemmego.org/app"
)

// IssuerResolver names the issuer a request is addressed to.
//
// One process can then be several authorization servers — one per tenant
// host, say — with each token's iss, each discovery document and each
// endpoint URL belonging to the host that served it. Returning false means
// this request's host is not an authorization server at all, and every
// protocol endpoint answers 404 there rather than issuing under some other
// host's name.
//
// The issuer is an absolute URL with no trailing slash, such as
// https://acme.example.com. It is compared byte for byte, so build it the
// same way every time.
type IssuerResolver func(r *http.Request) (issuer string, ok bool)

// WithIssuer returns a context carrying the issuer a request resolved to.
func WithIssuer(ctx context.Context, issuer string) context.Context {
	return context.WithValue(ctx, issuerKey{}, issuer)
}

// IssuerFrom returns the issuer a request resolved to, if one was resolved.
func IssuerFrom(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	issuer, ok := ctx.Value(issuerKey{}).(string)
	return issuer, ok && issuer != ""
}

type issuerKey struct{}

// WithIssuerResolver makes the issuer a property of the request rather than
// of the configuration. Without one, every request is served as cfg.Issuer.
func WithIssuerResolver(resolve IssuerResolver) ServerOption {
	return func(s *Server) { s.issuerResolver = resolve }
}

// issuer is the issuer this operation runs under: the one the request
// resolved to, or the configured one.
func (s *Server) issuer(ctx Context) string {
	if issuer, ok := IssuerFrom(ctx); ok {
		return issuer
	}
	return s.cfg.Issuer
}

// issuerIdentifier is the issuer as the discovery document spells it, with
// no trailing slash. RFC 9207 requires the iss parameter to be exactly that.
func (s *Server) issuerIdentifier(ctx Context) string {
	return strings.TrimRight(s.issuer(ctx), "/")
}

// defaultAudience is the aud of a token issued without a resource indicator.
//
// An audience that was configured explicitly is kept whatever the issuer.
// One that validate copied from the issuer follows the request's issuer
// instead, or a token issued under one host would name another as its
// audience.
func (s *Server) defaultAudience(ctx Context) string {
	if s.cfg.Audience != "" && !s.cfg.audienceFromIssuer {
		return s.cfg.Audience
	}
	return s.issuer(ctx)
}

// endpointURL builds an absolute URL under the route prefix for the issuer
// this operation runs under.
func (s *Server) endpointURL(ctx Context, path string) string {
	return strings.TrimRight(s.issuer(ctx), "/") + s.cfg.RoutePrefix + path
}

// rootURL builds an absolute URL at the site root for the issuer this
// operation runs under.
func (s *Server) rootURL(ctx Context, path string) string {
	return strings.TrimRight(s.issuer(ctx), "/") + path
}

// resolveIssuer attaches the request's issuer to its context. It reports
// false when a resolver is set and refuses the request.
//
// An issuer already on the context is kept, so an application that resolved
// it earlier in its own middleware is not second-guessed.
func (s *Server) resolveIssuer(r *http.Request) (*http.Request, bool) {
	if s.issuerResolver == nil {
		return r, true
	}
	if _, ok := IssuerFrom(r.Context()); ok {
		return r, true
	}
	issuer, ok := s.issuerResolver(r)
	if !ok || issuer == "" {
		return r, false
	}
	return r.WithContext(WithIssuer(r.Context(), issuer)), true
}

// bindIssuer wraps a raw protocol handler so it runs under the request's
// issuer, and answers 404 on a host that is not an authorization server.
//
// 404 rather than an OAuth error: on such a host the endpoint does not exist,
// and an error body naming the protocol would say otherwise.
func (s *Server) bindIssuer(next http.Handler) http.Handler {
	if s.issuerResolver == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bound, ok := s.resolveIssuer(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, bound)
	})
}

// bindIssuerTyped is bindIssuer for the routes that run through the
// framework's pipeline.
func (s *Server) bindIssuerTyped(c app.Context) error {
	if s.issuerResolver == nil {
		return c.Next()
	}
	bound, ok := s.resolveIssuer(c.Request())
	if !ok {
		return c.NotFound()
	}
	c.SetRequest(bound)
	return c.Next()
}
