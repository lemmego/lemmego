package oauth2

import "net/url"

// ClientCredentialsGrant issues a token that stands for the application
// itself, with no resource owner involved.
//
// No refresh token is issued: RFC 6749 section 4.4.3 says so, and the reason
// is that the client can always ask for another token with the credentials it
// already holds, so a refresh token would be a second credential with no
// additional capability and one more thing to leak.
func (s *Server) ClientCredentialsGrant(ctx Context, client *Client, params url.Values) (*TokenResponse, error) {
	if !client.AllowsGrant(GrantClientCredentials) {
		return nil, errorf(ErrCodeUnauthorizedClient,
			"this client is not registered for the client credentials grant")
	}
	// A public client's "credential" is its id, which is not a secret, so
	// there is nothing for this grant to authenticate.
	if client.IsPublic() {
		return nil, errorf(ErrCodeUnauthorizedClient,
			"the client credentials grant requires a confidential client")
	}

	scopes, err := s.validateScopes(client, ParseScopes(params.Get("scope")))
	if err != nil {
		return nil, err
	}

	// RFC 8707 applies here too: a machine may ask for a token for one
	// resource, and gets one only that resource accepts.
	requested, err := requestedResource(params)
	if err != nil {
		return nil, err
	}
	audience, err := s.resolveAudience(ctx, requested)
	if err != nil {
		return nil, err
	}

	family, err := newFamilyID()
	if err != nil {
		return nil, err
	}

	issued, response, err := s.issuePair(ctx, issueParams{
		ClientID:  client.ID,
		Scopes:    scopes,
		FamilyID:  family,
		Audience:  audience,
		AccessTTL: s.cfg.AccessTokenTTL,
	})
	if err != nil {
		return nil, errorf(ErrCodeServerError, "could not issue a token").WithCause(err)
	}
	if err := s.store.CreateAccessToken(ctx, issued.Access); err != nil {
		return nil, errorf(ErrCodeServerError, "could not record the token").WithCause(err)
	}
	return response, nil
}
