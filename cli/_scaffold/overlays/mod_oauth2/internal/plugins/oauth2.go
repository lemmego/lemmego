package plugins

import (
	"github.com/lemmego/lemmego/internal/models"
	"lemmego.org/app"
	"lemmego.org/auth"
	"lemmego.org/oauth2"
)

// OAuth2 runs this application as an OAuth 2.0 authorization *server*: other
// applications send people here to sign in, and this issues the tokens.
//
// It is not a client. Signing in with GitHub or Google is auth/social, which
// the authentication provider already wires.
//
// The store is not set, so the provider opens one over this application's own
// connection — the same pool everything else uses, rather than a second one
// with its own idea of the schema.
func OAuth2() app.Provider {
	// Settings come from OAUTH_* in .env. The iss claim of every token is
	// OAUTH_ISSUER, falling back to APP_URL: a wrong issuer breaks every
	// consumer and is invisible until somebody integrates, so it comes from
	// the one setting that already has to be right.
	return &oauth2.Provider{
		// Who the consent screen is asking. Returning false sends the visitor
		// to the login route instead, which is what should happen when an
		// authorization request arrives from somebody not signed in.
		//
		// The id auth verified, the string a session and a token carry, so
		// the store holds it whatever the model's key type is. It is set only
		// for a request auth resolved to a user.
		ResourceOwner: func(c app.Context) (string, bool) {
			if _, ok := auth.UserAs[*models.User](c); !ok {
				return "", false
			}
			return auth.UserID(c)
		},
	}
}
