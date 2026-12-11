// Package client is the client side of OAuth 2.0: an application connecting
// to someone else's API on a user's behalf — a Jira site, a Slack workspace,
// a Linear team — and keeping that connection alive. It is what
// lemmego.org/oauth2, an authorization server, deliberately is not.
//
// It covers the three things every such integration repeats: sending the
// user to authorize with a state that cannot be forged (NewState, ReadState),
// trading the returned code for tokens (Exchange), and handing out a current
// access token, refreshing and saving it when it has expired (AccessToken
// with a TokenStore). The token endpoint itself is golang.org/x/oauth2's.
//
// Signing in with a provider is auth's social sign-in, which keeps an
// identity rather than tokens; this package keeps the tokens.
package client

import (
	"context"
	"errors"
	"net/http"
	"time"

	"golang.org/x/oauth2"
)

// AuthStyle is how the client authenticates at the token endpoint.
type AuthStyle int

const (
	// AuthStyleAutoDetect tries the Authorization header, then the request
	// body, and remembers which the provider accepted.
	AuthStyleAutoDetect AuthStyle = iota
	// AuthStyleInParams sends the client id and secret in the request body.
	AuthStyleInParams
	// AuthStyleInHeader sends them as HTTP Basic credentials.
	AuthStyleInHeader
)

// DefaultRefreshSkew is how long before it expires a token is treated as
// expired, so a request does not set off with a token that lapses on the way.
const DefaultRefreshSkew = time.Minute

var (
	// ErrNoToken means the store has no token: the connection was never made
	// or has been removed.
	ErrNoToken = errors.New("oauth2 client: no token stored")

	// ErrNoRefreshToken means the access token expired and there is nothing
	// to renew it with; the user has to authorize again.
	ErrNoRefreshToken = errors.New("oauth2 client: token expired and no refresh token")
)

// Config is one provider an application connects to.
type Config struct {
	ClientID     string
	ClientSecret string

	// AuthURL is where the user is sent to authorize; TokenURL is where codes
	// and refresh tokens are exchanged.
	AuthURL  string
	TokenURL string

	// RedirectURL is the application's callback, as registered with the
	// provider.
	RedirectURL string

	// Scopes are requested space-separated, as RFC 6749 says. A provider
	// that wants another separator takes it through AuthParams["scope"].
	Scopes []string

	// AuthParams are added to the authorize URL: Atlassian's audience and
	// prompt, Slack's user_scope, and the like.
	AuthParams map[string]string

	AuthStyle AuthStyle

	// RefreshSkew overrides DefaultRefreshSkew.
	RefreshSkew time.Duration

	// HTTPClient makes the token requests; nil is http.DefaultClient.
	HTTPClient *http.Client
}

// Token is what the provider issued.
type Token struct {
	AccessToken  string
	RefreshToken string
	TokenType    string
	// Scope is what was granted, which may be less than was asked for.
	Scope string
	// Expiry is zero for a token that does not expire.
	Expiry time.Time

	raw *oauth2.Token
}

// Extra is a field of the token response beyond the standard ones: Slack's
// team, Atlassian's nothing, and so on. It is nil on a Token the store
// loaded, since only the fields above are kept.
func (t *Token) Extra(key string) any {
	if t == nil || t.raw == nil {
		return nil
	}
	return t.raw.Extra(key)
}

// Fresh reports whether the access token can still be used for skew longer.
func (t *Token) Fresh(skew time.Duration) bool {
	if t == nil || t.AccessToken == "" {
		return false
	}
	return t.Expiry.IsZero() || time.Now().Add(skew).Before(t.Expiry)
}

// AuthorizeURL is where to send the user, carrying state; NewState makes one
// that comes back verifiable.
func (c *Config) AuthorizeURL(state string) string {
	options := make([]oauth2.AuthCodeOption, 0, len(c.AuthParams))
	for key, value := range c.AuthParams {
		options = append(options, oauth2.SetAuthURLParam(key, value))
	}
	return c.oauth().AuthCodeURL(state, options...)
}

// Exchange trades the code the provider sent to the callback for tokens.
func (c *Config) Exchange(ctx context.Context, code string) (*Token, error) {
	if code == "" {
		return nil, errors.New("oauth2 client: no authorization code")
	}
	token, err := c.oauth().Exchange(c.context(ctx), code)
	if err != nil {
		return nil, err
	}
	return fromOAuth(token), nil
}

// Refresh renews tokens with a refresh token. A provider that does not
// rotate refresh tokens leaves the old one in place.
func (c *Config) Refresh(ctx context.Context, refreshToken string) (*Token, error) {
	if refreshToken == "" {
		return nil, ErrNoRefreshToken
	}
	token, err := c.oauth().TokenSource(c.context(ctx), &oauth2.Token{RefreshToken: refreshToken}).Token()
	if err != nil {
		return nil, err
	}
	return fromOAuth(token), nil
}

func (c *Config) oauth() *oauth2.Config {
	return &oauth2.Config{
		ClientID: c.ClientID, ClientSecret: c.ClientSecret, RedirectURL: c.RedirectURL, Scopes: c.Scopes,
		Endpoint: oauth2.Endpoint{AuthURL: c.AuthURL, TokenURL: c.TokenURL, AuthStyle: oauth2.AuthStyle(c.AuthStyle)},
	}
}

func (c *Config) context(ctx context.Context) context.Context {
	if c.HTTPClient == nil {
		return ctx
	}
	return context.WithValue(ctx, oauth2.HTTPClient, c.HTTPClient)
}

func (c *Config) skew() time.Duration {
	if c.RefreshSkew > 0 {
		return c.RefreshSkew
	}
	return DefaultRefreshSkew
}

func fromOAuth(token *oauth2.Token) *Token {
	scope, _ := token.Extra("scope").(string)
	return &Token{AccessToken: token.AccessToken, RefreshToken: token.RefreshToken, TokenType: token.TokenType,
		Scope: scope, Expiry: token.Expiry, raw: token}
}
