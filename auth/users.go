package auth

import (
	"context"
	"errors"
	"net/http"

	"lemmego.org/app"
	"lemmego.org/shared"
)

// Users is how auth reaches the application's users: by the identifier a
// credential carries, and by what a person types to sign in. It is the one
// thing an application supplies, and the model implements nothing:
//
//	&auth.Provider{Users: ormauth.Users[models.User]()}
//
// ormauth adapts the Lemmego ORM; `lemmego gen auth-adapter --orm gorm` (or bun)
// writes an adapter for GORM or Bun into the project; any other store is two
// methods.
//
// The contract both methods keep:
//
//   - Return an error satisfying errors.Is(err, ErrUserNotFound) when nobody
//     matches — including an id that does not even parse, which is a stale or
//     fabricated credential, not an outage. A missing user logs the
//     credential out (ByID) or fails the sign-in like a wrong password
//     (ByLogin).
//   - Return any other error only when the store could not answer. That is a
//     503, and the credential survives, so a database blip does not sign
//     everybody out.
//
// ByID runs once per authenticated request; ByLogin once per sign-in.
type Users interface {
	ByID(ctx context.Context, id string) (Account, error)
	ByLogin(ctx context.Context, login string) (Account, error)
}

// Account is a user as auth needs it: the identifier credentials carry, the
// password hash a sign-in is checked against, and the application's own user,
// which auth.UserAs returns to handlers.
type Account struct {
	// ID identifies the user in a session, a JWT's sub and a remember-me
	// token. It must not be empty.
	ID string

	// PasswordHash is the bcrypt hash of the user's password. Empty means
	// the account cannot sign in with a password (one made by a social
	// sign-in, say). ByID fills it too: a remember-me token is tied to the
	// hash it was issued under, so changing the password revokes it.
	PasswordHash string

	// User is the application's user, such as a *models.User.
	User any
}

// Identifier is an optional capability of a Users: telling the identifier of
// one of the application's user values. ormauth implements it, so
// apptest's ActingAs(user) and LoginAs(c, user) accept the model itself.
type Identifier interface {
	IDOf(user any) (string, bool)
}

// Rehasher is an optional capability of a Users: replacing a user's password
// hash. Attempt calls it after a successful sign-in whose hash was made at a
// different bcrypt cost than BCRYPT_ROUNDS asks for now, so raising the cost
// upgrades each hash as its owner next signs in. ormauth implements it. A
// failure is logged and the sign-in still succeeds.
type Rehasher interface {
	Rehash(ctx context.Context, id, hash string) error
}

// IDOf returns the identifier of user in the application a: an Account's ID,
// the ID the application's Users reports for its own user type (see
// Identifier), or a legacy UserProvider's GetID.
func IDOf(a app.App, user any) (string, bool) {
	switch u := user.(type) {
	case nil:
		return "", false
	case Account:
		return u.ID, u.ID != ""
	case *Account:
		if u == nil {
			return "", false
		}
		return u.ID, u.ID != ""
	}
	if a != nil {
		if au, ok := app.Lookup[*Auth](a); ok && au != nil {
			if ider, ok := au.users.(Identifier); ok {
				if id, ok := ider.IDOf(user); ok {
					return id, id != ""
				}
			}
		}
	}
	if p, ok := user.(UserProvider); ok && !isNilProvider(p) {
		id := p.GetID()
		return id, id != ""
	}
	return "", false
}

var (
	// ErrInvalidCredentials is every failed sign-in: no account has the
	// login, the password is wrong, or the account has no password. One
	// answer for all three, so the response cannot say which logins exist.
	// Attempt returns it as a *CredentialsError, which the application
	// answers as a validation error on the login field.
	ErrInvalidCredentials = errors.New("auth: invalid credentials")

	// ErrNoUsers reports that nothing is configured to look users up:
	// neither Provider.Users nor the deprecated Opts.UserLoader. Nothing
	// authenticates in this state.
	ErrNoUsers = errors.New("auth: no Users is configured; set auth.Provider{Users: …}, such as ormauth.Users[models.User]()")

	// ErrNoLogin reports a Users that cannot look a user up by login — the
	// LoaderUsers shim over a UserLoader — so Attempt cannot sign anybody in.
	ErrNoLogin = errors.New("auth: the configured Users cannot find a user by login; Attempt needs a Users with ByLogin, such as ormauth.Users[models.User]()")
)

// DefaultCredentialsMessage is what a failed sign-in says.
const DefaultCredentialsMessage = "These credentials do not match our records."

// CredentialsError is a failed sign-in, as Attempt returns it. It is
// errors.Is ErrInvalidCredentials, and it is a validation error on Field: an
// Inertia or HTML form goes back with the message under that field, and JSON
// gets 422 {"errors": {"email": ["These credentials do not match our
// records."]}}.
type CredentialsError struct {
	Field   string
	Message string
}

func (e *CredentialsError) Error() string { return "auth: invalid credentials" }

// Is reports ErrInvalidCredentials.
func (e *CredentialsError) Is(target error) bool { return target == ErrInvalidCredentials }

// As makes the error a shared.ValidationErrors with Message under Field, and
// an app.HttpError answering 422, for the application's error handling.
func (e *CredentialsError) As(target any) bool {
	switch t := target.(type) {
	case *shared.ValidationErrors:
		*t = shared.ValidationErrors{e.Field: {e.Message}}
		return true
	case *app.HttpError:
		*t = &app.UnprocessableEntityError{HttpMessage: app.HttpMessage{Status: http.StatusUnprocessableEntity, Message: e.Message}}
		return true
	}
	return false
}

// LoaderUsers adapts a v0.7 UserLoader to Users, for an application moving
// over. ByID calls the loader; ByLogin returns ErrNoLogin, so Attempt needs
// a real Users. A user with a GetPassword method — a UserProvider, or a model
// that kept only that one — has its password hash read through it, which
// remember-me needs.
//
// Deprecated: implement Users, or use ormauth.Users[T](). LoaderUsers is
// removed in v0.9.0, with UserLoader.
func LoaderUsers(loader UserLoader) Users { return loaderUsers{loader: loader} }

type loaderUsers struct{ loader UserLoader }

// passwordHolder is the one method of UserProvider a hash is read through. A
// model moved off UserProvider drops GetID and GetUsername — Users carries
// the id and the login — and keeps GetPassword for this.
type passwordHolder interface{ GetPassword() string }

func (l loaderUsers) ByID(ctx context.Context, id string) (Account, error) {
	c, ok := ctx.(*app.Ctx)
	if !ok || c == nil {
		return Account{}, errors.New("auth: a UserLoader needs the request's *app.Ctx, and was given another context")
	}
	user, err := l.loader(c, id)
	if err != nil {
		return Account{}, err
	}
	account := Account{ID: id, User: user}
	if p, ok := user.(passwordHolder); ok && !isNilUser(user) {
		account.PasswordHash = p.GetPassword()
	}
	return account, nil
}

func (l loaderUsers) ByLogin(context.Context, string) (Account, error) {
	return Account{}, ErrNoLogin
}
