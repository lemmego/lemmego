package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"lemmego.org/app"
	"lemmego.org/db"
)

// RememberCookie is the cookie a remember-me token travels in.
const RememberCookie = "remember_token"

// DefaultRememberLifetime is how long a remember-me token lasts from the
// sign-in that issued it: AUTH_REMEMBER_LIFETIME, 30 days by default.
const DefaultRememberLifetime = 30 * 24 * time.Hour

// RememberToken is one remember-me token as it is stored: never the secret
// itself, only its SHA-256, so a leaked table signs nobody in.
//
// The cookie holds "selector:validator". The selector finds the row; the
// validator is compared, in constant time, against Hash. Each use replaces
// the token with a new one (rotation), so a stolen cookie works at most until
// its owner's next visit. Fingerprint ties the token to the password hash it
// was issued under, so a password change revokes every token. ExpiresAt is
// read by the application's clock.
type RememberToken struct {
	Selector    string
	Hash        string // hex SHA-256 of the validator
	UserID      string
	Fingerprint string // hex SHA-256 of the account's password hash, first 32 characters
	ExpiresAt   time.Time
}

// RememberStore keeps remember-me tokens. The default is a remember_tokens
// table on the application's SQL connection (see RememberTokensTable); set
// Provider.RememberTokens for another.
type RememberStore interface {
	// Save stores a new token.
	Save(ctx context.Context, token RememberToken) error
	// Find returns the token with selector, or ErrRememberTokenNotFound.
	Find(ctx context.Context, selector string) (RememberToken, error)
	// Delete removes the token with selector; a missing one is not an error.
	Delete(ctx context.Context, selector string) error
	// DeleteUser removes every token of one user.
	DeleteUser(ctx context.Context, userID string) error
}

// RememberPruner is a RememberStore that can delete the tokens that have
// expired. A token is deleted when it is used, replaced or revoked, but one
// whose browser never comes back stays in the store past its expiry, a row
// per sign-in nobody returned from; PruneExpired deletes those. The default
// SQL store implements it, and so may any other:
//
//	s.Call("auth:prune-remember-tokens", auth.PruneRememberTokens(s.App())).Daily().OnOneRunner()
type RememberPruner interface {
	// PruneExpired deletes every token that expired at or before now,
	// reporting how many it deleted.
	PruneExpired(ctx context.Context, now time.Time) (int64, error)
}

// ErrRememberPruneUnsupported reports PruneRememberTokens on an application
// whose RememberStore does not implement RememberPruner.
var ErrRememberPruneUnsupported = errors.New("auth: the remember-me store cannot delete expired tokens; implement auth.RememberPruner")

// PruneRememberTokens returns a task that deletes the expired remember-me
// tokens of a's authenticator, by the application's clock, for the
// scheduler:
//
//	queue.Provider{Tasks: func(s *scheduler.Schedule) {
//	    s.Call("auth:prune-remember-tokens", auth.PruneRememberTokens(s.App())).Daily().OnOneRunner()
//	}}
//
// An application with nowhere to keep tokens has none to prune, and the task
// does nothing; a store that cannot prune fails it with
// ErrRememberPruneUnsupported, so the schedule says so rather than nothing
// happening.
func PruneRememberTokens(a app.App) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		_, err := Get(a).PruneRememberTokens(ctx, a.Clock().Now())
		return err
	}
}

// PruneRememberTokens deletes the remember-me tokens that expired at or
// before now from the store, and reports how many it deleted. See the
// package-level PruneRememberTokens for scheduling it.
func (a *Auth) PruneRememberTokens(ctx context.Context, now time.Time) (int64, error) {
	if a.remember == nil {
		return 0, nil
	}
	pruner, ok := a.remember.(RememberPruner)
	if !ok {
		return 0, fmt.Errorf("%w (%T)", ErrRememberPruneUnsupported, a.remember)
	}
	n, err := pruner.PruneExpired(ctx, now)
	if n > 0 {
		slog.Info("auth: deleted expired remember-me tokens", "count", n)
	}
	return n, err
}

var (
	// ErrRememberTokenNotFound is a RememberStore's answer for a selector
	// it does not hold.
	ErrRememberTokenNotFound = errors.New("auth: remember-me token not found")

	// ErrRememberUnavailable reports Remember(true) in an application with
	// nowhere to keep the token: no SQL connection and no
	// Provider.RememberTokens. Attempt checks it before signing anybody in.
	ErrRememberUnavailable = errors.New("auth: remember-me needs somewhere to keep its tokens: register a database connector (the remember_tokens table) or set auth.Provider{RememberTokens: …}")
)

// RememberTokensTable is the CREATE TABLE for the default store's table, in
// dialect d. The scaffold's migration runs it; an existing project adds a
// migration that does.
func RememberTokensTable(d db.Dialect) []string {
	switch d {
	case db.Postgres:
		return []string{
			`CREATE TABLE remember_tokens (
				selector    VARCHAR(32)  NOT NULL PRIMARY KEY,
				token_hash  VARCHAR(64)  NOT NULL,
				user_id     VARCHAR(191) NOT NULL,
				fingerprint VARCHAR(32)  NOT NULL,
				expires_at  BIGINT       NOT NULL
			)`,
			`CREATE INDEX remember_tokens_user_id_idx ON remember_tokens (user_id)`,
		}
	case db.MySQL:
		return []string{
			`CREATE TABLE remember_tokens (
				selector    VARCHAR(32)  COLLATE utf8mb4_bin NOT NULL PRIMARY KEY,
				token_hash  VARCHAR(64)  NOT NULL,
				user_id     VARCHAR(191) NOT NULL,
				fingerprint VARCHAR(32)  NOT NULL,
				expires_at  BIGINT       NOT NULL,
				INDEX remember_tokens_user_id_idx (user_id)
			)`,
		}
	}
	return []string{
		`CREATE TABLE remember_tokens (
			selector    TEXT    NOT NULL PRIMARY KEY,
			token_hash  TEXT    NOT NULL,
			user_id     TEXT    NOT NULL,
			fingerprint TEXT    NOT NULL,
			expires_at  INTEGER NOT NULL
		)`,
		`CREATE INDEX remember_tokens_user_id_idx ON remember_tokens (user_id)`,
	}
}

// sqlRememberStore is the default RememberStore, on the application's
// connection. Expiry is stored as Unix seconds, which every database and
// driver reads back the same way.
type sqlRememberStore struct {
	pool                                  *sql.DB
	save, find, remove, removeUser, prune string
}

// rememberPruneBatch is how many expired tokens one statement of
// PruneExpired deletes, so a backlog is cleared in short statements rather
// than one long one holding the table's locks.
const rememberPruneBatch = 1000

// NewSQLRememberStore returns the default store, on conn's pool and in its
// dialect, keeping tokens in the remember_tokens table.
func NewSQLRememberStore(conn db.Connection) RememberStore {
	d := conn.Dialect()
	p := func(n int) string { return db.Placeholder(d, n) }
	return &sqlRememberStore{
		pool: conn.SQLDB(),
		save: "INSERT INTO remember_tokens (selector, token_hash, user_id, fingerprint, expires_at) VALUES (" +
			p(1) + ", " + p(2) + ", " + p(3) + ", " + p(4) + ", " + p(5) + ")",
		find:       "SELECT token_hash, user_id, fingerprint, expires_at FROM remember_tokens WHERE selector = " + p(1),
		remove:     "DELETE FROM remember_tokens WHERE selector = " + p(1),
		removeUser: "DELETE FROM remember_tokens WHERE user_id = " + p(1),
		// A bounded batch by primary key, the same on every database: the
		// derived table is how MySQL takes a LIMIT inside IN (error 1235)
		// and a subquery of the table it deletes from (error 1093).
		prune: "DELETE FROM remember_tokens WHERE selector IN (SELECT selector FROM (SELECT selector FROM remember_tokens WHERE expires_at <= " +
			p(1) + " LIMIT " + fmt.Sprint(rememberPruneBatch) + ") expired)",
	}
}

// PruneExpired deletes the tokens that expired at or before now, a batch
// per statement until none is left. It uses the index on expires_at that
// the scaffold's migration creates (see the upgrade notes for an existing
// table); without it each batch reads the whole table.
func (s *sqlRememberStore) PruneExpired(ctx context.Context, now time.Time) (int64, error) {
	var total int64
	for {
		result, err := s.pool.ExecContext(ctx, s.prune, now.Unix())
		if err != nil {
			return total, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return total, err
		}
		total += n
		if n < rememberPruneBatch {
			return total, nil
		}
	}
}

func (s *sqlRememberStore) Save(ctx context.Context, t RememberToken) error {
	_, err := s.pool.ExecContext(ctx, s.save, t.Selector, t.Hash, t.UserID, t.Fingerprint, t.ExpiresAt.Unix())
	return err
}

func (s *sqlRememberStore) Find(ctx context.Context, selector string) (RememberToken, error) {
	t := RememberToken{Selector: selector}
	var expires int64
	err := s.pool.QueryRowContext(ctx, s.find, selector).Scan(&t.Hash, &t.UserID, &t.Fingerprint, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return RememberToken{}, ErrRememberTokenNotFound
	}
	if err != nil {
		return RememberToken{}, err
	}
	t.ExpiresAt = time.Unix(expires, 0)
	return t, nil
}

func (s *sqlRememberStore) Delete(ctx context.Context, selector string) error {
	_, err := s.pool.ExecContext(ctx, s.remove, selector)
	return err
}

func (s *sqlRememberStore) DeleteUser(ctx context.Context, userID string) error {
	_, err := s.pool.ExecContext(ctx, s.removeUser, userID)
	return err
}

// fingerprint is what ties a token to the password hash it was issued under.
func fingerprint(passwordHash string) string {
	sum := sha256.Sum256([]byte(passwordHash))
	return hex.EncodeToString(sum[:])[:32]
}

func hashValidator(validator string) string {
	sum := sha256.Sum256([]byte(validator))
	return hex.EncodeToString(sum[:])
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

var cookiePart = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

func parseRememberCookie(value string) (selector, validator string, ok bool) {
	selector, validator, ok = strings.Cut(value, ":")
	if !ok || !cookiePart.MatchString(selector) || !cookiePart.MatchString(validator) {
		return "", "", false
	}
	return selector, validator, true
}

// issueRemember stores a new token for account, expiring at expires, and sets
// its cookie.
func (a *Auth) issueRemember(c app.Context, account Account, expires time.Time) error {
	selector, err := randomToken(18)
	if err != nil {
		return err
	}
	validator, err := randomToken(32)
	if err != nil {
		return err
	}
	token := RememberToken{
		Selector:    selector,
		Hash:        hashValidator(validator),
		UserID:      account.ID,
		Fingerprint: fingerprint(account.PasswordHash),
		ExpiresAt:   expires,
	}
	if err := a.remember.Save(c, token); err != nil {
		return fmt.Errorf("auth: saving the remember-me token: %w", err)
	}
	maxAge := int(expires.Sub(c.Now()) / time.Second)
	if maxAge < 1 {
		maxAge = 1
	}
	c.SetCookie(a.cookie(RememberCookie, selector+":"+validator, maxAge))
	c.Set(issuedKey, selector)
	return nil
}

// issuedKey is the selector of the token this request issued.
const issuedKey = "auth:remember_issued"

// forgetIssued deletes the token this request issued and expires its cookie,
// for a sign-in that failed after issuing it.
func (a *Auth) forgetIssued(c app.Context) {
	if selector, _ := c.Get(issuedKey).(string); selector != "" && a.remember != nil {
		_ = a.remember.Delete(c, selector)
	}
	c.SetCookie(a.cookie(RememberCookie, "", -1))
}

// forgetRemember deletes the token the request's cookie names, if any, and
// expires the cookie.
func (a *Auth) forgetRemember(c app.Context) {
	cookie, err := c.Request().Cookie(RememberCookie)
	if err != nil || cookie.Value == "" {
		return
	}
	if a.remember != nil {
		if selector, _, ok := parseRememberCookie(cookie.Value); ok {
			if err := a.remember.Delete(c, selector); err != nil {
				slog.Error("auth: could not delete the remember-me token on logout", "error", err)
			}
		}
	}
	c.SetCookie(a.cookie(RememberCookie, "", -1))
}

// fromRemember finds the account the request's remember-me cookie names,
// when it has a valid one, replacing the token with a new one; the caller
// signs that account in, so the rest of the visit runs on the session. A
// missing, expired or revoked token is an anonymous request (false), not an
// error; only a store that cannot answer is one.
//
// A token is spent only where its replacement can be sent. On a Context with
// no response writer — NewContext(a, nil, r) — the request is anonymous and
// the store is not touched: replacing the token there deleted the one the
// browser holds and lost the cookie naming the new one, so the request that
// could have sent it found neither and signed the reader out.
//
// And it is spent once per request. The answer is kept on the request (see
// app.Memo), so a second Context built from it — a hook's, a wrapped
// handler's — gets the account the first one signed in, rather than looking
// up the token the first just replaced, finding it gone and expiring the
// cookie the first had set. fresh is false for that second answer, which
// signs the account in without announcing a second LoggedIn.
func (a *Auth) fromRemember(c app.Context) (account Account, remembered, fresh bool, err error) {
	if a.remember == nil || a.users == nil || c.ResponseWriter() == nil {
		return Account{}, false, false, nil
	}
	cookie, err := c.Request().Cookie(RememberCookie)
	if err != nil || cookie.Value == "" {
		return Account{}, false, false, nil
	}
	loaded := false
	answer, err := app.Memo(c, "auth:remember:"+cookie.Value, func() (rememberAnswer, error) {
		loaded = true
		account, remembered, err := a.useRemember(c, cookie.Value)
		return rememberAnswer{account: account, remembered: remembered}, err
	})
	if err != nil {
		return Account{}, false, false, err
	}
	return answer.account, answer.remembered, loaded, nil
}

// rememberAnswer is what one request's remember-me cookie came to.
type rememberAnswer struct {
	account    Account
	remembered bool
}

// useRemember checks the token value names and, when it is good, replaces
// it: fromRemember's work, done once per request.
func (a *Auth) useRemember(c app.Context, value string) (Account, bool, error) {
	forget := func() { c.SetCookie(a.cookie(RememberCookie, "", -1)) }
	selector, validator, ok := parseRememberCookie(value)
	if !ok {
		forget()
		return Account{}, false, nil
	}
	token, err := a.remember.Find(c, selector)
	if errors.Is(err, ErrRememberTokenNotFound) {
		forget()
		return Account{}, false, nil
	}
	if err != nil {
		return Account{}, false, unavailable(fmt.Errorf("finding the remember-me token: %w", err))
	}
	now := c.Now()
	if !now.Before(token.ExpiresAt) {
		_ = a.remember.Delete(c, selector)
		forget()
		return Account{}, false, nil
	}
	if subtle.ConstantTimeCompare([]byte(hashValidator(validator)), []byte(token.Hash)) != 1 {
		// The selector is right and the secret is not: somebody holds a
		// guessed or stolen half. Revoking the user's tokens costs its owner
		// one sign-in and the holder everything.
		slog.Warn("auth: a remember-me token was presented with the wrong secret; revoking the user's tokens", "user_id", token.UserID)
		_ = a.remember.DeleteUser(c, token.UserID)
		forget()
		return Account{}, false, nil
	}
	account, err := a.users.ByID(c, token.UserID)
	if errors.Is(err, ErrUserNotFound) || (err == nil && isNilUser(account.User)) {
		_ = a.remember.DeleteUser(c, token.UserID)
		forget()
		return Account{}, false, nil
	}
	if err != nil {
		return Account{}, false, unavailable(err)
	}
	if subtle.ConstantTimeCompare([]byte(fingerprint(account.PasswordHash)), []byte(token.Fingerprint)) != 1 {
		// The password changed since the token was issued.
		_ = a.remember.DeleteUser(c, token.UserID)
		forget()
		return Account{}, false, nil
	}
	if account.ID == "" {
		account.ID = token.UserID
	}
	// Rotate: the token just used is spent, and its replacement keeps the
	// original expiry, so remembering lasts the lifetime from the sign-in.
	if err := a.remember.Delete(c, selector); err != nil {
		return Account{}, false, unavailable(fmt.Errorf("rotating the remember-me token: %w", err))
	}
	if err := a.issueRemember(c, account, token.ExpiresAt); err != nil {
		return Account{}, false, unavailable(err)
	}
	return account, true, nil
}

// Forget revokes every remember-me token of the user with id, signing them
// out of every browser that was remembered. A password change does this by
// itself; call it when signing a user out everywhere for another reason.
func Forget(c app.Context, id string) error {
	a := Get(c.App())
	if a.remember == nil {
		return nil
	}
	return a.remember.DeleteUser(c, id)
}

// cookie is one of auth's cookies, with the session cookie's settings.
func (a *Auth) cookie(name, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     a.cookiePath,
		Domain:   a.cookieDomain,
		Secure:   a.cookieSecure,
		HttpOnly: a.cookieHTTPOnly,
		SameSite: a.cookieSameSite,
		MaxAge:   maxAge,
	}
}
