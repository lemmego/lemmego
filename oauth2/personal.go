package oauth2

import (
	"errors"
	"sort"
	"time"
)

// PersonalAccessClientID is the well-known id of the client personal access
// tokens are issued against.
//
// Passport keeps a whole table to record which client this is. A fixed id
// does the same job: there is one such client, it is created by
// oauth:install, and a lookup by primary key needs no extra table.
const PersonalAccessClientID = "personal-access-client"

// PersonalAccessTokenRequest describes a personal access token to issue.
type PersonalAccessTokenRequest struct {
	// UserID owns the token. Required.
	UserID string

	// Name is the label the user recognises the token by.
	Name string

	// Scopes the token grants, within what the personal access client may
	// hold.
	Scopes Scopes

	// TTL is how long the token lives. Zero is the configured
	// personal_token lifetime, which is also the most it may be: a longer
	// one is cut to it. Negative is refused.
	TTL time.Duration

	// Resource is the RFC 8707 resource the token is for, resolved through
	// the ResourceResolver under the issuer on ctx — so a token made for
	// https://acme.example.com/mcp carries that as its aud and only that
	// resource accepts it. Empty is the default audience, which Verify and
	// Protect accept.
	Resource string
}

// IssuePersonalAccessToken issues a long-lived token a user made for
// themselves, the way a repository host issues an API token.
//
// It is not an HTTP grant: there is no client to authenticate and no redirect
// to follow, so it is called from the application's own settings page. The
// name is stored on the row so the user can recognise it later and revoke the
// right one. No refresh token is issued.
func (s *Server) IssuePersonalAccessToken(ctx Context, req PersonalAccessTokenRequest) (*TokenResponse, *AccessToken, error) {
	if req.UserID == "" {
		return nil, nil, errorf(ErrCodeInvalidRequest, "a personal access token needs a user")
	}
	if req.TTL < 0 {
		return nil, nil, errorf(ErrCodeInvalidRequest, "a personal access token cannot have a negative lifetime")
	}
	ttl := s.cfg.PersonalTokenTTL
	if req.TTL > 0 && req.TTL < ttl {
		ttl = req.TTL
	}

	client, err := s.personalAccessClient(ctx)
	if err != nil {
		return nil, nil, err
	}

	granted, err := s.validateScopes(client, req.Scopes)
	if err != nil {
		return nil, nil, err
	}

	// Only a named resource goes through the resolver. A token made without
	// one has always carried the default audience, and an application's
	// resolver may map an absent resource elsewhere for the authorize flow.
	audience := s.defaultAudience(ctx)
	if req.Resource != "" {
		if audience, err = s.resolveAudience(ctx, req.Resource); err != nil {
			return nil, nil, err
		}
	}

	family, err := newFamilyID()
	if err != nil {
		return nil, nil, err
	}

	issued, response, err := s.issuePair(ctx, issueParams{
		UserID:    req.UserID,
		ClientID:  client.ID,
		Name:      req.Name,
		Scopes:    granted,
		FamilyID:  family,
		Audience:  audience,
		AccessTTL: ttl,
	})
	if err != nil {
		return nil, nil, errorf(ErrCodeServerError, "could not issue a token").WithCause(err)
	}
	if err := s.store.CreateAccessToken(ctx, issued.Access); err != nil {
		return nil, nil, errorf(ErrCodeServerError, "could not record the token").WithCause(err)
	}
	return response, issued.Access, nil
}

// CreatePersonalAccessToken issues a personal access token for the default
// audience with the configured lifetime. It is IssuePersonalAccessToken with
// only a user, a name and scopes.
func (s *Server) CreatePersonalAccessToken(ctx Context, userID, name string, scopes Scopes) (*TokenResponse, *AccessToken, error) {
	return s.IssuePersonalAccessToken(ctx, PersonalAccessTokenRequest{UserID: userID, Name: name, Scopes: scopes})
}

func (s *Server) personalAccessClient(ctx Context) (*Client, error) {
	client, err := s.store.Client(ctx, PersonalAccessClientID)
	if err != nil {
		return nil, errorf(ErrCodeServerError,
			"no personal access client exists; run `lemmego run oauth:client --personal`").WithCause(err)
	}
	if client.Revoked || !client.AllowsGrant(GrantPersonalAccess) {
		return nil, errorf(ErrCodeServerError,
			"the personal access client is revoked or not registered for the grant")
	}
	return client, nil
}

// PersonalAccessTokens returns a user's live personal access tokens — not
// revoked, not expired — newest first. The token itself is never stored, so
// what is listed is the row: its ID, Name, Scopes, Audience and dates.
func (s *Server) PersonalAccessTokens(ctx Context, userID string) ([]AccessToken, error) {
	if userID == "" {
		return nil, nil
	}
	tokens, err := s.store.AccessTokensForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	var out []AccessToken
	for _, token := range tokens {
		if token.ClientID == PersonalAccessClientID && live(token.Revoked, token.ExpiresAt, now) {
			out = append(out, *token)
		}
	}
	sort.Slice(out, func(i, j int) bool { return newerFirst(out[i].CreatedAt, out[j].CreatedAt, out[i].ID, out[j].ID) })
	return out, nil
}

// RevokePersonalAccessToken revokes one of a user's personal access tokens.
//
// A token that is not that user's — another user's, or one issued to an
// application rather than made by hand — is ErrNotFound, the same as one that
// does not exist, so the call cannot be used to learn which ids are real.
// Revoking a token already revoked succeeds.
func (s *Server) RevokePersonalAccessToken(ctx Context, userID, tokenID string) error {
	if userID == "" || tokenID == "" {
		return ErrNotFound
	}
	token, err := s.store.AccessToken(ctx, tokenID)
	if err != nil {
		return err
	}
	if token.UserID != userID || token.ClientID != PersonalAccessClientID {
		return ErrNotFound
	}
	if token.Revoked {
		return nil
	}
	return s.store.RevokeAccessToken(ctx, tokenID, s.now())
}

// Authorization is one application a user has granted access, as a
// "connected applications" page lists it.
type Authorization struct {
	Client *Client

	// Scopes is everything the user's live tokens for the client grant.
	Scopes Scopes

	// Audience is the resource the most recent of those tokens is for.
	Audience string

	// CreatedAt is when the oldest live token was issued, and ExpiresAt
	// when the last one expires — for a grant that refreshes, the refresh
	// token's expiry.
	CreatedAt time.Time
	ExpiresAt time.Time

	// LastUsedAt is when the application last used any access token of
	// this grant — the live grant, not one the user disconnected before —
	// to within LastUsedInterval; nil if it never has.
	LastUsedAt *time.Time
}

// Authorizations returns the applications a user has granted access that
// still hold a live token — an access token or a refresh token, not revoked
// and not expired — one per client, most recently granted first.
//
// Personal access tokens are not listed; PersonalAccessTokens lists those.
// Nor is a client that has been revoked or deleted. Grants under every issuer
// are included: under an IssuerResolver, filter on Audience or Client.Issuer
// to show one host's.
func (s *Server) Authorizations(ctx Context, userID string) ([]Authorization, error) {
	if userID == "" {
		return nil, nil
	}
	access, err := s.store.AccessTokensForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	refresh, err := s.store.RefreshTokensForUser(ctx, userID)
	if err != nil {
		return nil, err
	}

	type grant struct {
		Authorization
		latest   time.Time
		scopes   []string
		families map[string]bool
	}
	now := s.now()
	byClient := map[string]*grant{}
	add := func(clientID, familyID string, revoked bool, scopes Scopes, audience string, created, expires time.Time) {
		if clientID == PersonalAccessClientID || !live(revoked, expires, now) {
			return
		}
		g, ok := byClient[clientID]
		if !ok {
			g = &grant{Authorization: Authorization{CreatedAt: created, ExpiresAt: expires}, families: map[string]bool{}}
			byClient[clientID] = g
		}
		g.families[familyID] = true
		g.scopes = append(g.scopes, scopes...)
		if created.Before(g.CreatedAt) {
			g.CreatedAt = created
		}
		if expires.After(g.ExpiresAt) {
			g.ExpiresAt = expires
		}
		if !created.Before(g.latest) {
			g.latest = created
			g.Audience = audience
		}
	}
	for _, token := range access {
		add(token.ClientID, token.FamilyID, token.Revoked, token.Scopes, token.Audience, token.CreatedAt, token.ExpiresAt)
	}
	for _, token := range refresh {
		add(token.ClientID, token.FamilyID, token.Revoked, token.Scopes, token.Audience, token.CreatedAt, token.ExpiresAt)
	}
	// Last use is read across every access token of a live grant, expired
	// and rotated ones included: an application that refreshed an hour ago
	// last used the token it refreshed away. A family the user disconnected
	// is not live, so reconnecting starts from never.
	for _, token := range access {
		g, ok := byClient[token.ClientID]
		if !ok || !g.families[token.FamilyID] || token.LastUsedAt == nil {
			continue
		}
		if g.LastUsedAt == nil || token.LastUsedAt.After(*g.LastUsedAt) {
			used := *token.LastUsedAt
			g.LastUsedAt = &used
		}
	}

	out := make([]Authorization, 0, len(byClient))
	for clientID, g := range byClient {
		client, err := s.store.Client(ctx, clientID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if client.Revoked {
			continue
		}
		g.Client = client
		g.Scopes = newScopes(g.scopes)
		if g.Audience == "" {
			g.Audience = s.defaultAudience(ctx)
		}
		out = append(out, g.Authorization)
	}
	sort.Slice(out, func(i, j int) bool {
		return newerFirst(out[i].CreatedAt, out[j].CreatedAt, out[i].Client.ID, out[j].Client.ID)
	})
	return out, nil
}

// RevokeAuthorization disconnects an application from a user: every access
// and refresh token the user granted the client is revoked, so the
// application can neither call the API nor refresh its way back in. The
// client itself, and other users' grants to it, are untouched.
//
// The personal access client is refused with ErrNotFound; a personal access
// token is revoked one at a time with RevokePersonalAccessToken.
func (s *Server) RevokeAuthorization(ctx Context, userID, clientID string) error {
	if userID == "" || clientID == "" || clientID == PersonalAccessClientID {
		return ErrNotFound
	}
	return s.store.RevokeForUserClient(ctx, userID, clientID, s.now())
}

// live reports whether a token still counts.
func live(revoked bool, expires, now time.Time) bool {
	return !revoked && expires.After(now)
}

// newerFirst orders by time, newest first, with the id breaking ties so the
// order is stable whatever the store returned.
func newerFirst(a, b time.Time, aID, bID string) bool {
	if !a.Equal(b) {
		return a.After(b)
	}
	return aID < bID
}
