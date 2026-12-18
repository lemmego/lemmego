package oauth2

import (
	"errors"
	"testing"
	"time"
)

func graceHarness(t *testing.T, grace time.Duration) *harness {
	t.Helper()
	return newHarness(t, func(cfg *Config) { cfg.ReuseGracePeriod = grace })
}

// liveRefreshTokens counts the refresh tokens of a family that can still be
// used: neither revoked nor rotated, and unexpired.
func (h *harness) liveRefreshTokens(userID, familyID string) int {
	h.t.Helper()
	tokens, err := h.store.RefreshTokensForUser(ctxOf(h.t), userID)
	if err != nil {
		h.t.Fatal(err)
	}
	live := 0
	for _, token := range tokens {
		if token.FamilyID == familyID && !token.Revoked && token.RotatedTo == "" && token.ExpiresAt.After(h.clock.Now()) {
			live++
		}
	}
	return live
}

func (h *harness) familyOf(refreshToken string) string {
	h.t.Helper()
	stored, err := h.store.RefreshToken(ctxOf(h.t), hashToken(refreshToken))
	if err != nil {
		h.t.Fatal(err)
	}
	return stored.FamilyID
}

// Two workers refreshing with the same token inside the grace period both
// succeed, and the family is left with exactly one usable refresh token.
func TestARotatedRefreshTokenWithinTheGracePeriodRefreshesAgain(t *testing.T) {
	h := graceHarness(t, 30*time.Second)
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)
	granted := h.grantFor(client, secret, "user-1", "read write")
	family := h.familyOf(granted.RefreshToken)

	first, err := h.refresh(client, secret, granted.RefreshToken, "read")
	if err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(10 * time.Second)
	second, err := h.refresh(client, secret, granted.RefreshToken, "")
	if err != nil {
		t.Fatalf("a second refresh within the grace period = %v, want success", err)
	}
	if second.RefreshToken == "" || second.RefreshToken == first.RefreshToken {
		t.Errorf("the second refresh returned refresh token %q", second.RefreshToken)
	}
	if second.Scope != "read" {
		t.Errorf("scope = %q, want the successor's narrowed %q", second.Scope, "read")
	}
	if got := h.liveRefreshTokens("user-1", family); got != 1 {
		t.Errorf("%d live refresh tokens in the family, want exactly 1", got)
	}
	for name, token := range map[string]string{"first": first.AccessToken, "second": second.AccessToken} {
		if _, err := h.server.Verify(ctxOf(t), token); err != nil {
			t.Errorf("the %s access token = %v; the family was revoked", name, err)
		}
	}

	// The token the second refresh returned is the grant's from now on.
	h.clock.Advance(time.Hour)
	if _, err := h.refresh(client, secret, second.RefreshToken, ""); err != nil {
		t.Errorf("refreshing with the surviving token = %v", err)
	}
}

// Past the grace period a rotated token is reuse, as without one: the whole
// family is revoked.
func TestARotatedRefreshTokenAfterTheGracePeriodIsReuse(t *testing.T) {
	h := graceHarness(t, 30*time.Second)
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)
	granted := h.grantFor(client, secret, "user-1", "read")

	first, err := h.refresh(client, secret, granted.RefreshToken, "")
	if err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(31 * time.Second)
	_, err = h.refresh(client, secret, granted.RefreshToken, "")
	if got := refreshDescription(t, err); got != reusedRefresh {
		t.Errorf("after the grace period = %q, want %q", got, reusedRefresh)
	}
	if _, err := h.server.Verify(ctxOf(t), first.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("the family survived a reuse: %v", err)
	}
	_, err = h.refresh(client, secret, first.RefreshToken, "")
	if got := refreshDescription(t, err); got != revokedRefresh {
		t.Errorf("the successor = %q, want %q", got, revokedRefresh)
	}
}

// No grace period is today's behaviour: even an immediate second refresh is
// reuse.
func TestWithoutAGracePeriodAnImmediateSecondRefreshIsReuse(t *testing.T) {
	h := graceHarness(t, 0)
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)
	granted := h.grantFor(client, secret, "user-1", "read")

	first, err := h.refresh(client, secret, granted.RefreshToken, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.refresh(client, secret, granted.RefreshToken, "")
	if got := refreshDescription(t, err); got != reusedRefresh {
		t.Errorf("a second refresh with no grace period = %q, want %q", got, reusedRefresh)
	}
	if _, err := h.server.Verify(ctxOf(t), first.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("the family survived a reuse: %v", err)
	}
}

// Grace covers a token that was rotated, not one that was revoked: a
// disconnected grant stays disconnected however soon it is presented.
func TestTheGracePeriodDoesNotReviveARevokedGrant(t *testing.T) {
	h := graceHarness(t, 30*time.Second)
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)

	granted := h.grantFor(client, secret, "user-1", "read")
	if err := h.server.RevokeAuthorization(ctxOf(t), "user-1", client.ID); err != nil {
		t.Fatal(err)
	}
	_, err := h.refresh(client, secret, granted.RefreshToken, "")
	if got := refreshDescription(t, err); got != revokedRefresh {
		t.Errorf("a revoked token within the grace period = %q, want %q", got, revokedRefresh)
	}

	// Rotated, and then the grant was revoked: the successor is revoked, so
	// the rotated token gets no grace either.
	granted = h.grantFor(client, secret, "user-1", "read")
	if _, err := h.refresh(client, secret, granted.RefreshToken, ""); err != nil {
		t.Fatal(err)
	}
	if err := h.server.RevokeAuthorization(ctxOf(t), "user-1", client.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.refresh(client, secret, granted.RefreshToken, ""); protocolCode(err) != ErrCodeInvalidGrant {
		t.Errorf("a rotated token of a revoked grant within the grace period = %v, want invalid_grant", err)
	}
}

// Only the token just before the live one gets grace. One two rotations back
// is reuse even inside the period.
func TestOnlyTheImmediatePredecessorGetsGrace(t *testing.T) {
	h := graceHarness(t, 30*time.Second)
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)
	granted := h.grantFor(client, secret, "user-1", "read")

	first, err := h.refresh(client, secret, granted.RefreshToken, "")
	if err != nil {
		t.Fatal(err)
	}
	latest, err := h.refresh(client, secret, first.RefreshToken, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.refresh(client, secret, granted.RefreshToken, "")
	if got := refreshDescription(t, err); got != reusedRefresh {
		t.Errorf("a token two rotations back = %q, want %q", got, reusedRefresh)
	}
	if _, err := h.server.Verify(ctxOf(t), latest.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("the family survived: %v", err)
	}
}
