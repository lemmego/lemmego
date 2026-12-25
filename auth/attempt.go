package auth

import (
	"errors"
	"log/slog"

	"golang.org/x/crypto/bcrypt"
	"lemmego.org/app"
	"lemmego.org/event"
	"lemmego.org/utils"
)

// Option changes how Attempt or LoginAs signs somebody in.
type Option func(*signIn)

type signIn struct {
	remember bool
	field    string
	message  string
	users    Users
}

// Remember keeps the user signed in across browser restarts when remember is
// true — a "Remember me" checkbox's value — with a remember-me token that
// lasts AUTH_REMEMBER_LIFETIME (30 days by default) from this sign-in.
func Remember(remember bool) Option { return func(s *signIn) { s.remember = remember } }

// Field names the form field a failed sign-in's message is reported under;
// "email" by default.
func Field(name string) Option { return func(s *signIn) { s.field = name } }

// Message replaces what a failed sign-in says.
func Message(text string) Option { return func(s *signIn) { s.message = text } }

// Using looks the sign-in up through users rather than the provider's Users,
// for an application with more than one kind of account — staff and
// customers, workspace owners and their members — each signing in on its own
// form:
//
//	auth.Attempt(c, in.Email, in.Password, auth.Using(owners))
//
// The Account's ID is what the session then carries, so it must be one the
// provider's Users resolves with ByID (a qualified id, with auth.Subjects).
func Using(users Users) Option { return func(s *signIn) { s.users = users } }

func options(opts []Option) signIn {
	s := signIn{field: "email", message: DefaultCredentialsMessage}
	for _, opt := range opts {
		if opt != nil {
			opt(&s)
		}
	}
	return s
}

// LoggedIn is dispatched after somebody signs in: by Attempt, LoginAs, or a
// remember-me token (Remembered).
type LoggedIn struct {
	ID         string
	User       any
	Remembered bool
}

// LoggedOut is dispatched after Logout, with the id that was signed in, when
// there was one.
type LoggedOut struct{ ID string }

// LoginFailed is dispatched when Attempt refuses a sign-in, with the login
// that was tried. It does not say why: that is what the response must not
// say either.
type LoginFailed struct{ Login string }

// Attempt signs in whoever login and password belong to:
//
//	if err := auth.Attempt(c, in.Email, in.Password, auth.Remember(in.Remember)); err != nil {
//	    return err
//	}
//	return c.Redirect(auth.Intended(c, "/dashboard"))
//
// It looks the user up through Users.ByLogin, compares the password with the
// account's bcrypt hash, and then does what LoginAs does: renews the session
// id against fixation, writes the id into it, mints the JWT when one is
// configured, and with Remember(true) issues a remember-me token.
//
// Every refusal — no such login, a wrong password, an account without one —
// is the same *CredentialsError (errors.Is ErrInvalidCredentials), answered as
// a validation error on the "email" field (see Field), and takes the same
// time: a login nobody has still spends a bcrypt comparison. A hash made at
// another cost than BCRYPT_ROUNDS is replaced on success when Users is a
// Rehasher. LoggedIn or LoginFailed is dispatched, and a listener's error is
// returned.
//
// The JWT minted for the sign-in, for an API to return, is auth.Token(c).
func Attempt(c app.Context, login, password string, opts ...Option) error {
	return Get(c.App()).Attempt(c, login, password, opts...)
}

// Attempt is the package-level Attempt on this Auth.
func (a *Auth) Attempt(c app.Context, login, password string, opts ...Option) error {
	o := options(opts)
	users := a.users
	if o.users != nil {
		users = o.users
	}
	if users == nil {
		return ErrNoUsers
	}
	if o.remember && a.remember == nil {
		return ErrRememberUnavailable
	}

	account, err := users.ByLogin(c, login)
	switch {
	case errors.Is(err, ErrNoLogin):
		return err
	case errors.Is(err, ErrUserNotFound):
		spendAComparison(password)
		return a.refuse(c, login, o)
	case err != nil:
		slog.Error("auth: the user store could not answer a sign-in", "error", err)
		return unavailable(err)
	}
	if account.PasswordHash == "" || isNilUser(account.User) {
		spendAComparison(password)
		return a.refuse(c, login, o)
	}
	if err := compareHashAndPassword([]byte(account.PasswordHash), []byte(password)); err != nil {
		return a.refuse(c, login, o)
	}

	if hash, ok := a.rehash(c, users, account, password); ok {
		// A remember-me token is tied to the hash the account has now.
		account.PasswordHash = hash
	}
	_, err = a.signIn(c, account, o)
	return err
}

func (a *Auth) refuse(c app.Context, login string, o signIn) error {
	refused := &CredentialsError{Field: o.field, Message: o.message}
	if err := dispatch(c, LoginFailed{Login: login}); err != nil {
		return errors.Join(refused, err)
	}
	return refused
}

// rehash replaces a hash made at another cost than the configured one,
// returning the new hash when it stored one.
func (a *Auth) rehash(c app.Context, users Users, account Account, password string) (string, bool) {
	rehasher, ok := users.(Rehasher)
	if !ok {
		return "", false
	}
	cost, err := bcrypt.Cost([]byte(account.PasswordHash))
	if err != nil {
		return "", false
	}
	want, err := utils.BcryptRounds()
	if err != nil || want == cost {
		return "", false
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), want)
	if err != nil {
		return "", false
	}
	if err := rehasher.Rehash(c, account.ID, string(hash)); err != nil {
		slog.Error("auth: could not replace a password hash at the new cost", "error", err, "user_id", account.ID)
		return "", false
	}
	return string(hash), true
}

// signIn establishes the identity, issues a remember-me token when asked,
// and announces it.
// It returns the JWT it minted, if any. With Remember(true) the token is
// stored before anybody is signed in, so a store that cannot keep it fails
// the sign-in rather than leaving a session behind an error.
func (a *Auth) signIn(c app.Context, account Account, o signIn) (string, error) {
	if o.remember {
		if a.remember == nil || c == nil {
			return "", ErrRememberUnavailable
		}
		if err := a.issueRemember(c, account, c.Now().Add(a.rememberLifetime)); err != nil {
			return "", err
		}
	}
	res := a.establish(c, account)
	if res.Err != nil {
		if o.remember {
			a.forgetIssued(c)
		}
		return "", res.Err
	}
	return res.JwtToken, dispatch(c, LoggedIn{ID: account.ID, User: account.User})
}

// Token returns the JWT minted for the sign-in this request made, for an API
// to hand to its client. It is "" when none was minted: no JWT secret, or no
// sign-in.
func Token(c app.Context) string {
	token, _ := c.Get(tokenKey).(string)
	return token
}

// dispatch announces an auth event, doing nothing in an application without
// listeners.
func dispatch[E any](c app.Context, e E) error {
	if c == nil {
		return nil
	}
	err := event.Dispatch(c, e)
	if errors.Is(err, event.ErrNoListeners) {
		return nil
	}
	return err
}
