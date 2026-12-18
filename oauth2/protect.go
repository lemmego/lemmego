package oauth2

import (
	"net/http"
	"strings"

	"lemmego.org/app"
	"lemmego.org/auth"
)

// principalKey is where a verified token is put on the request context.
const principalKey = "oauth:principal"

// ProtectOptions configures ProtectWith.
type ProtectOptions struct {
	// Scopes the token must grant, all of them.
	Scopes []string

	// Audience names this resource server, for a token issued with an RFC
	// 8707 resource indicator: the token is then checked with VerifyFor and
	// one issued for any other resource is refused as invalid_token. It is
	// asked per request, under the request's issuer, and an empty answer
	// refuses every token rather than falling back to the default audience.
	// Left nil, tokens are checked with Verify, for the default audience.
	Audience func(c app.Context) string

	// ResourceMetadata is the URL of this resource's RFC 9728 metadata,
	// usually ProtectedResourceMetadataURL of the audience. It is sent as
	// resource_metadata in every challenge, which is how a client that
	// arrived without a token finds the authorization server. Empty leaves
	// it out.
	ResourceMetadata func(c app.Context) string

	// Realm is the challenge's realm. Empty is "api".
	Realm string
}

// Protect returns middleware that requires a valid access token, and
// optionally particular scopes. It is ProtectWith with only Scopes set.
func (p *Provider) Protect(scopes ...string) app.Handler {
	return p.ProtectWith(ProtectOptions{Scopes: scopes})
}

// ProtectWith returns middleware that requires a valid access token.
//
// A refusal carries the challenge RFC 6750 and RFC 9728 section 5.1 call for:
// no token is 401 with resource_metadata and scope but no error, so a client
// knows to go and get one; a token that is invalid, expired or for another
// audience is 401 invalid_token; and a valid token lacking a scope is 403
// insufficient_scope naming the scopes required.
//
// It records the token's subject with auth, which then runs the application's
// own loader — so a handler written against auth.UserAs receives the same
// concrete type here as it does behind a session cookie. This package still
// has no opinion about what a user is; it hands over an id, which is a
// narrower coupling than passing an object, and auth never learns that this
// package exists.
func (p *Provider) ProtectWith(o ProtectOptions) app.Handler {
	required := newScopes(o.Scopes)
	realm := o.Realm
	if realm == "" {
		realm = "api"
	}

	return func(c app.Context) error {
		server := p.Server()
		if server == nil {
			return c.SetStatus(http.StatusInternalServerError).
				JSON(app.M{"error": ErrCodeServerError, "error_description": "the oauth2 server is not configured"})
		}

		// The resource server answers on the same host as the issuer, so a
		// token is checked against the issuer this request resolves to. The
		// bound request is handed on, so the Audience and ResourceMetadata
		// hooks and the handler see the issuer too.
		request, issuerOK := server.resolveIssuer(c.Request())
		if issuerOK && request != c.Request() {
			c.SetRequest(request)
		}

		metadata := ""
		if o.ResourceMetadata != nil {
			metadata = o.ResourceMetadata(c)
		}
		challenge := func(code, description string, scope Scopes) string {
			return bearerChallenge(
				"realm", realm,
				"error", code,
				"error_description", description,
				"resource_metadata", metadata,
				"scope", scope.String(),
			)
		}

		token, ok := bearerToken(c.Header("Authorization"))
		if !ok {
			const description = "an access token is required"
			c.SetHeader("WWW-Authenticate", challenge("", "", required))
			return c.SetStatus(http.StatusUnauthorized).
				JSON(app.M{"error": "unauthorized", "error_description": description})
		}

		invalid := func() error {
			const description = "the access token is invalid or has expired"
			c.SetHeader("WWW-Authenticate", challenge(ErrCodeInvalidToken, description, nil))
			return c.SetStatus(http.StatusUnauthorized).
				JSON(app.M{"error": ErrCodeInvalidToken, "error_description": description})
		}
		if !issuerOK {
			return invalid()
		}

		var (
			principal *Principal
			err       error
		)
		if o.Audience != nil {
			principal, err = server.VerifyFor(request.Context(), token, o.Audience(c))
		} else {
			principal, err = server.Verify(request.Context(), token)
		}
		if err != nil {
			return invalid()
		}
		if !principal.Scopes.HasAll(required) {
			// RFC 6750 section 3.1: insufficient_scope is 403, not 401 —
			// the token is valid, it simply does not grant this.
			description := "this token does not grant " + required.String()
			c.SetHeader("WWW-Authenticate", challenge(ErrCodeInsufficientScope, description, required))
			return c.SetStatus(http.StatusForbidden).JSON(app.M{
				"error":             ErrCodeInsufficientScope,
				"error_description": description,
				"scope":             required.String(),
			})
		}

		c.Set(principalKey, principal)

		if principal.UserID != "" {
			// auth loads the user from here; the handler downstream sees the
			// application's own type.
			auth.SetSubject(c, principal.UserID)
			return c.Next()
		}

		// A client-credentials token: a machine acting as itself, with no
		// user behind it. Marking it authenticated is the truth. The old
		// behaviour put the *Principal under auth's user key so that
		// AuthUser was "never nil" — which falsified the one promise auth
		// makes, and did it silently: UserAs returns false and the handler
		// renders a logged-out page.
		auth.SetAuthenticated(c)
		return c.Next()
	}
}

// PrincipalFrom returns the verified token on a request, if there is one.
func PrincipalFrom(c app.Context) (*Principal, bool) {
	principal, ok := c.Get(principalKey).(*Principal)
	return principal, ok
}

// bearerToken reads a token from an Authorization header.
//
// The scheme is parsed rather than trimmed as a literal prefix: "Bearer " is
// what a standards-compliant client sends, the comparison is
// case-insensitive per RFC 7235, and a token containing the word "bearer"
// must not be mangled.
func bearerToken(header string) (string, bool) {
	scheme, token, found := strings.Cut(strings.TrimSpace(header), " ")
	if !found || !strings.EqualFold(scheme, "bearer") {
		return "", false
	}
	if token = strings.TrimSpace(token); token == "" {
		return "", false
	}
	return token, true
}
