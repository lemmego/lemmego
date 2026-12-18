package oauth2

import (
	"errors"
	"net/url"
)

// RefreshTokens exchanges a refresh token for a new pair.
//
// Rotation is the default: the presented token is spent and a new one issued.
// Presenting a spent token revokes the entire family — including the
// successor the honest client is holding. That is the correct outcome and not
// an over-reaction: one of the two holders is an attacker, the server cannot
// tell which, so both are made to authenticate again. RFC 6819 section
// 5.2.2.3.
//
// With a ReuseGracePeriod, a spent token presented again within that long of
// its rotation is answered instead — see refreshWithinGrace.
func (s *Server) RefreshTokens(ctx Context, client *Client, params url.Values) (*TokenResponse, error) {
	if !client.AllowsGrant(GrantRefreshToken) {
		return nil, errorf(ErrCodeUnauthorizedClient,
			"this client is not registered for the refresh token grant")
	}

	presented := params.Get("refresh_token")
	if presented == "" {
		return nil, errorf(ErrCodeInvalidRequest, "refresh_token is required")
	}
	presentedID := hashToken(presented)

	stored, err := s.store.RefreshToken(ctx, presentedID)
	if errors.Is(err, ErrNotFound) {
		return nil, errInvalidRefresh
	}
	if err != nil {
		return nil, errorf(ErrCodeServerError, "could not read the refresh token").WithCause(err)
	}

	// Bound client, checked before anything else is done with the token: a
	// refresh token issued to one client must not be usable by another even
	// if that other client is otherwise legitimate.
	if !constantTimeEqual(stored.ClientID, client.ID) {
		_ = s.store.RevokeFamily(ctx, stored.FamilyID, s.now())
		return nil, errInvalidRefresh
	}

	// The audience stays the one the grant was made for. A row written
	// before the column existed reads as the default audience, which is
	// what its tokens always carried.
	audience := stored.Audience
	if audience == "" {
		audience = s.defaultAudience(ctx)
	}
	if err := s.confirmResource(ctx, params, audience); err != nil {
		return nil, err
	}

	scopes := stored.Scopes
	if requested := ParseScopes(params.Get("scope")); len(requested) > 0 {
		// RFC 6749 section 6: the scope of a refreshed token may be narrowed
		// but never widened, and never beyond what the original grant held.
		if !requested.Subset(stored.Scopes) {
			return nil, errorf(ErrCodeInvalidScope,
				"a refreshed token cannot be granted scopes the original was not")
		}
		scopes = requested
	}

	issued, response, err := s.issuePair(ctx, issueParams{
		UserID:      stored.UserID,
		ClientID:    client.ID,
		Scopes:      scopes,
		FamilyID:    stored.FamilyID,
		Audience:    audience,
		AccessTTL:   s.cfg.AccessTokenTTL,
		RefreshTTL:  s.cfg.RefreshTokenTTL,
		WithRefresh: s.cfg.RefreshRotation,
	})
	if err != nil {
		return nil, errorf(ErrCodeServerError, "could not issue a token").WithCause(err)
	}

	// Without rotation the presented token stays valid and only a new access
	// token is issued. That is weaker and is not the default, but a
	// deployment with clients that cannot store a new token may need it.
	if !s.cfg.RefreshRotation {
		if err := s.store.CreateAccessToken(ctx, issued.Access); err != nil {
			return nil, errorf(ErrCodeServerError, "could not record the token").WithCause(err)
		}
		response.RefreshToken = presented
		return response, nil
	}

	old, err := s.store.RotateRefresh(ctx, presentedID, issued, s.now())
	switch {
	case errors.Is(err, ErrRefreshReused):
		if old != nil && old.RotatedTo != "" && s.cfg.ReuseGracePeriod > 0 {
			if response, handled, err := s.refreshWithinGrace(ctx, client, params, old); handled {
				return response, err
			}
		}
		if err := s.store.RevokeFamily(ctx, stored.FamilyID, s.now()); err != nil {
			return nil, errorf(ErrCodeServerError, "could not revoke the token family").WithCause(err)
		}
		// A token that was rotated has a successor, so presenting it again is
		// reuse — the theft signal. One revoked without being rotated was
		// disconnected, by the user or an administrator, and saying it was
		// reused would send whoever reads the error looking for a thief.
		if old == nil {
			old = stored
		}
		if old.RotatedTo == "" {
			return nil, errRevokedRefresh
		}
		return nil, errorf(ErrCodeInvalidGrant,
			"this refresh token has already been used; every token from the same authorization has been revoked")
	case errors.Is(err, ErrExpired):
		return nil, errInvalidRefresh
	case errors.Is(err, ErrNotFound):
		return nil, errInvalidRefresh
	case err != nil:
		return nil, errorf(ErrCodeServerError, "could not rotate the refresh token").WithCause(err)
	}
	return response, nil
}

// refreshWithinGrace answers a rotated refresh token presented again within
// ReuseGracePeriod of its rotation — a client that refreshed from two workers
// at once, or crashed before saving what the first refresh returned — instead
// of treating it as theft (RFC 9700 section 4.14.2).
//
// Only the immediate predecessor of the family's live refresh token is
// honoured: the token presented must have been rotated to a successor that
// is itself unrevoked, unrotated and unexpired, and that rotation — the
// successor's CreatedAt — must be no older than the grace period. A token two
// rotations back, or one whose family has been revoked, gets no grace and is
// handled as reuse.
//
// Only hashes are stored, so the successor's plaintext cannot be handed back.
// The successor is rotated instead, atomically, to a new refresh token issued
// with a new access token: the caller receives the new pair, and the family
// still has exactly one live refresh token. The successor's holder, if it
// presents it within the grace period, is answered the same way.
//
// handled is false when no grace applies and the caller should treat the
// token as reused.
func (s *Server) refreshWithinGrace(ctx Context, client *Client, params url.Values, old *RefreshToken) (*TokenResponse, bool, error) {
	successor, err := s.store.RefreshToken(ctx, old.RotatedTo)
	if err != nil {
		return nil, false, nil
	}
	now := s.now()
	if successor.Revoked || successor.RotatedTo != "" || !successor.ExpiresAt.After(now) ||
		successor.FamilyID != old.FamilyID || !constantTimeEqual(successor.ClientID, client.ID) ||
		now.Sub(successor.CreatedAt) > s.cfg.ReuseGracePeriod {
		return nil, false, nil
	}

	// What the grant holds now is the successor's, which a refresh may
	// already have narrowed; the presented token cannot widen it back.
	scopes := successor.Scopes
	if requested := ParseScopes(params.Get("scope")); len(requested) > 0 {
		if !requested.Subset(successor.Scopes) {
			return nil, true, errorf(ErrCodeInvalidScope,
				"a refreshed token cannot be granted scopes the original was not")
		}
		scopes = requested
	}
	audience := successor.Audience
	if audience == "" {
		audience = s.defaultAudience(ctx)
	}

	issued, response, err := s.issuePair(ctx, issueParams{
		UserID:      successor.UserID,
		ClientID:    client.ID,
		Scopes:      scopes,
		FamilyID:    successor.FamilyID,
		Audience:    audience,
		AccessTTL:   s.cfg.AccessTokenTTL,
		RefreshTTL:  s.cfg.RefreshTokenTTL,
		WithRefresh: true,
	})
	if err != nil {
		return nil, true, errorf(ErrCodeServerError, "could not issue a token").WithCause(err)
	}

	_, err = s.store.RotateRefresh(ctx, successor.ID, issued, now)
	switch {
	case err == nil:
		return response, true, nil
	case errors.Is(err, ErrRefreshReused), errors.Is(err, ErrExpired), errors.Is(err, ErrNotFound):
		// The successor moved on between the read and the rotation: another
		// refresh in the same burst won. This caller is refused, but nothing
		// suggests theft, so the family is left alone.
		return nil, true, errInvalidRefresh
	default:
		return nil, true, errorf(ErrCodeServerError, "could not rotate the refresh token").WithCause(err)
	}
}

// errInvalidRefresh is one message for every way a refresh token can be
// unusable. Telling a client whether a token was unknown, expired or bound to
// another client is an oracle, and nothing legitimate needs the distinction.
var errInvalidRefresh = errorf(ErrCodeInvalidGrant, "the refresh token is invalid or has expired")

// errRevokedRefresh is a refresh token revoked rather than rotated: its
// grant was disconnected, and the client has to ask the user again.
var errRevokedRefresh = errorf(ErrCodeInvalidGrant, "this refresh token has been revoked")
