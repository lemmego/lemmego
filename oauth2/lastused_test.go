package oauth2

import (
	"context"
	"errors"
	"testing"
	"time"
)

// touchCounter counts the writes verification makes, so a test can tell a
// throttled write from one per request.
type touchCounter struct {
	*MemoryStore
	touches int
	fail    error
}

func (s *touchCounter) TouchAccessToken(ctx context.Context, jti string, now, staleBefore time.Time) error {
	s.touches++
	if s.fail != nil {
		return s.fail
	}
	return s.MemoryStore.TouchAccessToken(ctx, jti, now, staleBefore)
}

func (h *harness) countTouches() *touchCounter {
	h.t.Helper()
	counter := &touchCounter{MemoryStore: h.store.(*MemoryStore)}
	h.server.store = counter
	return counter
}

func (h *harness) lastUsed(jti string) *time.Time {
	h.t.Helper()
	row, err := h.store.AccessToken(ctxOf(h.t), jti)
	if err != nil {
		h.t.Fatal(err)
	}
	return row.LastUsedAt
}

func sameTime(got *time.Time, want time.Time) bool { return got != nil && got.Equal(want) }

// A personal access token shows when it was last used, and a client calling
// all day costs one write per interval rather than one per request.
func TestVerifyRecordsLastUsedAtMostOncePerInterval(t *testing.T) {
	h := newHarness(t)
	h.personalAccessClient()
	counter := h.countTouches()
	ctx := ctxOf(t)

	response, token, err := h.server.CreatePersonalAccessToken(ctx, "user-1", "laptop", Scopes{"read"})
	if err != nil {
		t.Fatal(err)
	}
	if got := h.lastUsed(token.ID); got != nil {
		t.Fatalf("a token never used has LastUsedAt %v", got)
	}

	first := h.clock.Now()
	if _, err := h.server.Verify(ctx, response.AccessToken); err != nil {
		t.Fatal(err)
	}
	if got := h.lastUsed(token.ID); !sameTime(got, first) {
		t.Fatalf("LastUsedAt = %v after a verification at %v", got, first)
	}

	for range 10 {
		h.clock.Advance(20 * time.Second)
		if _, err := h.server.Verify(ctx, response.AccessToken); err != nil {
			t.Fatal(err)
		}
	}
	if counter.touches != 1 {
		t.Errorf("%d writes for 11 verifications within the interval, want 1", counter.touches)
	}
	if got := h.lastUsed(token.ID); !sameTime(got, first) {
		t.Errorf("LastUsedAt moved to %v within the interval", got)
	}

	h.clock.Advance(LastUsedInterval)
	later := h.clock.Now()
	if _, err := h.server.Verify(ctx, response.AccessToken); err != nil {
		t.Fatal(err)
	}
	if got := h.lastUsed(token.ID); !sameTime(got, later) {
		t.Errorf("LastUsedAt = %v after the interval, want %v", got, later)
	}
	if counter.touches != 2 {
		t.Errorf("%d writes, want 2", counter.touches)
	}

	listed, err := h.server.PersonalAccessTokens(ctx, "user-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || !sameTime(listed[0].LastUsedAt, later) {
		t.Errorf("PersonalAccessTokens does not carry LastUsedAt: %#v", listed)
	}
}

// VerifyFor — what Protect uses with an audience — records use as well.
func TestVerifyForRecordsLastUsed(t *testing.T) {
	h := newHarness(t)
	h.personalAccessClient()
	ctx := ctxOf(t)

	response, token, err := h.server.IssuePersonalAccessToken(ctx, PersonalAccessTokenRequest{
		UserID: "user-1", Name: "Claude", Scopes: Scopes{"read"}, Resource: mcpResource,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.server.VerifyFor(ctx, response.AccessToken, mcpResource); err != nil {
		t.Fatal(err)
	}
	if got := h.lastUsed(token.ID); !sameTime(got, h.clock.Now()) {
		t.Errorf("LastUsedAt = %v after VerifyFor", got)
	}
}

// Recording use is bookkeeping. A request that authenticated must not be
// refused because the write did not land.
func TestAFailedLastUsedWriteDoesNotFailVerification(t *testing.T) {
	h := newHarness(t)
	h.personalAccessClient()
	counter := h.countTouches()
	counter.fail = errors.New("the database went away")

	response, _, err := h.server.CreatePersonalAccessToken(ctxOf(t), "user-1", "laptop", Scopes{"read"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.server.Verify(ctxOf(t), response.AccessToken); err != nil {
		t.Errorf("Verify = %v after a failed last-used write, want success", err)
	}
	if counter.touches != 1 {
		t.Errorf("%d writes attempted, want 1", counter.touches)
	}
}

// A connected application's last use is the latest across its grant,
// including an access token it has since refreshed away — but not a grant the
// user disconnected before connecting again.
func TestAuthorizationsReportWhenTheGrantWasLastUsed(t *testing.T) {
	h := newHarness(t)
	ctx := ctxOf(t)
	client, secret := h.confidentialClient("app", GrantAuthorizationCode, GrantRefreshToken)

	granted := h.grantFor(client, secret, "user-1", "read")
	grants, err := h.server.Authorizations(ctx, "user-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(grants) != 1 || grants[0].LastUsedAt != nil {
		t.Fatalf("a grant never used: %#v", grants)
	}

	h.clock.Advance(time.Minute)
	used := h.clock.Now()
	if _, err := h.server.Verify(ctx, granted.AccessToken); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(time.Minute)
	if _, err := h.refresh(client, secret, granted.RefreshToken, ""); err != nil {
		t.Fatal(err)
	}
	// Every access token has expired by now; the refresh token keeps the
	// grant live, and its last use is still the one recorded.
	h.clock.Advance(h.server.cfg.AccessTokenTTL + time.Minute)
	grants, err = h.server.Authorizations(ctx, "user-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(grants) != 1 || !sameTime(grants[0].LastUsedAt, used) {
		t.Fatalf("LastUsedAt after a refresh = %#v, want %v", grants, used)
	}

	if err := h.server.RevokeAuthorization(ctx, "user-1", client.ID); err != nil {
		t.Fatal(err)
	}
	h.grantFor(client, secret, "user-1", "read")
	grants, err = h.server.Authorizations(ctx, "user-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(grants) != 1 || grants[0].LastUsedAt != nil {
		t.Errorf("a reconnected application inherits the old grant's use: %v", grants[0].LastUsedAt)
	}
}
