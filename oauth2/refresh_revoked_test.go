package oauth2

import (
	"errors"
	"testing"
)

func refreshDescription(t *testing.T, err error) string {
	t.Helper()
	var protocol *Error
	if !errors.As(err, &protocol) || protocol.Code != ErrCodeInvalidGrant {
		t.Fatalf("refresh = %v, want invalid_grant", err)
	}
	return protocol.Description
}

const (
	revokedRefresh = "this refresh token has been revoked"
	reusedRefresh  = "this refresh token has already been used; every token from the same authorization has been revoked"
)

// A disconnected application's refresh token was revoked, not reused, and
// the error says so rather than sending somebody looking for a thief.
func TestARevokedRefreshTokenIsReportedAsRevoked(t *testing.T) {
	h := newHarness(t)
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)
	granted := h.grantFor(client, secret, "user-1", "read")

	if err := h.server.RevokeAuthorization(ctxOf(t), "user-1", client.ID); err != nil {
		t.Fatal(err)
	}
	_, err := h.refresh(client, secret, granted.RefreshToken, "")
	if got := refreshDescription(t, err); got != revokedRefresh {
		t.Errorf("refresh after a revoke = %q, want %q", got, revokedRefresh)
	}
}

// Presenting a rotated token again is reuse: the message says so and the
// whole family, the successor included, is revoked.
func TestAReusedRefreshTokenIsStillReportedAsReused(t *testing.T) {
	h := newHarness(t)
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)
	granted := h.grantFor(client, secret, "user-1", "read")

	successor, err := h.refresh(client, secret, granted.RefreshToken, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.refresh(client, secret, granted.RefreshToken, "")
	if got := refreshDescription(t, err); got != reusedRefresh {
		t.Errorf("replaying a rotated token = %q, want %q", got, reusedRefresh)
	}
	if _, err := h.server.Verify(ctxOf(t), successor.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("the successor's access token survived the reuse: %v", err)
	}
	// The successor was revoked with its family, not rotated, so it reads as
	// revoked.
	_, err = h.refresh(client, secret, successor.RefreshToken, "")
	if got := refreshDescription(t, err); got != revokedRefresh {
		t.Errorf("the successor after the reuse = %q, want %q", got, revokedRefresh)
	}
}
