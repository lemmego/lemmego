package oauth2

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/golang-jwt/jwt/v5"
)

// ResourceResolver turns an RFC 8707 resource indicator into the audience
// of the token issued for it.
//
// requested is the resource parameter exactly as the client sent it, and
// empty when it sent none. Return the audience the token should carry, or an
// error to refuse the request with invalid_target. Returning an empty
// audience and no error falls back to the default audience.
//
// The hook is where an application says which of its URLs are protected
// resources. Mapping both https://acme.example.com and
// https://acme.example.com/mcp to the latter, for instance, lets a client
// name either and receive a token only the MCP endpoint accepts.
type ResourceResolver func(ctx context.Context, issuer, requested string) (audience string, err error)

// WithResourceResolver replaces DefaultResource as the way a resource
// indicator becomes an audience.
func WithResourceResolver(resolve ResourceResolver) ServerOption {
	return func(s *Server) { s.resourceResolver = resolve }
}

// DefaultResource is the resolution used without a ResourceResolver.
//
// A request naming no resource gets fallback, which is the configured
// audience or else the issuer — the audience every token carried before
// resource indicators existed. One naming a resource gets that resource as
// its audience, provided it is an absolute URI with no fragment (RFC 8707
// section 2) on the issuer's own origin. Anything else is refused: a token
// whose audience is another site's URL is a token this server has no
// business minting.
func DefaultResource(issuer, requested, fallback string) (string, error) {
	if requested == "" {
		return fallback, nil
	}
	target, err := url.Parse(requested)
	if err != nil || !target.IsAbs() || target.Host == "" {
		return "", errorf(ErrCodeInvalidTarget, "the resource must be an absolute URI")
	}
	if target.Fragment != "" || strings.Contains(requested, "#") {
		return "", errorf(ErrCodeInvalidTarget, "the resource must not contain a fragment")
	}
	if target.User != nil {
		return "", errorf(ErrCodeInvalidTarget, "the resource must not contain userinfo")
	}
	origin, err := url.Parse(issuer)
	if err != nil || !strings.EqualFold(origin.Scheme, target.Scheme) || !strings.EqualFold(origin.Host, target.Host) {
		return "", errorf(ErrCodeInvalidTarget, "this server does not issue tokens for that resource")
	}
	return requested, nil
}

// resolveAudience is the audience for a requested resource under the issuer
// this operation runs under.
func (s *Server) resolveAudience(ctx Context, requested string) (string, error) {
	issuer := s.issuer(ctx)
	fallback := s.defaultAudience(ctx)

	if s.resourceResolver == nil {
		return DefaultResource(issuer, requested, fallback)
	}
	audience, err := s.resourceResolver(ctx, issuer, requested)
	if err != nil {
		var protocolErr *Error
		if errors.As(err, &protocolErr) {
			return "", protocolErr
		}
		return "", errorf(ErrCodeInvalidTarget, "this server does not issue tokens for that resource").WithCause(err)
	}
	if audience == "" {
		return fallback, nil
	}
	return audience, nil
}

// requestedResource reads the resource parameter.
//
// RFC 8707 lets a client name several, for a token valid at each. This
// server issues a token for exactly one audience, so more than one is
// refused rather than one being picked silently.
func requestedResource(params url.Values) (string, error) {
	values := params["resource"]
	switch len(values) {
	case 0:
		return "", nil
	case 1:
		return values[0], nil
	default:
		return "", errorf(ErrCodeInvalidTarget, "only one resource may be requested")
	}
}

// confirmResource checks a resource named at the token endpoint against the
// audience the grant already holds.
//
// Naming none is always allowed and keeps the grant's audience. Naming one
// must resolve to that same audience: a token endpoint that let the resource
// change would turn a token consented to for one API into a token for
// another.
func (s *Server) confirmResource(ctx Context, params url.Values, audience string) error {
	requested, err := requestedResource(params)
	if err != nil || requested == "" {
		return err
	}
	resolved, err := s.resolveAudience(ctx, requested)
	if err != nil {
		return err
	}
	if resolved != audience {
		return errorf(ErrCodeInvalidTarget, "the resource does not match the authorization")
	}
	return nil
}

// VerifyFor checks an access token issued for one audience — the resource
// server identifier it was requested for — and resolves it to a principal.
//
// Verify accepts only tokens for the default audience. A resource server
// that receives tokens issued with an RFC 8707 resource indicator uses this
// instead, naming itself, so a token issued for a different resource on the
// same host is refused. Like Verify, it records the token's LastUsedAt.
func (s *Server) VerifyFor(ctx Context, raw, audience string) (*Principal, error) {
	if audience == "" {
		return nil, ErrInvalidToken
	}
	principal, row, err := s.verify(ctx, raw, jwt.WithAudience(audience))
	if err != nil {
		return nil, err
	}
	s.recordUse(ctx, row)
	return principal, nil
}
