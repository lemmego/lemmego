// Package auth is authentication: it signs users in, by session, bearer token
// or remember-me cookie, and tells a handler who is making the request. For
// deciding what that user may do — authorization — see lemmego.org/authz.
//
// Give the provider a Users — how auth finds a user by the id a credential
// carries and by what a person types to sign in — and the model implements
// nothing:
//
//	&auth.Provider{Users: ormauth.Users[models.User]()}
//
// lemmego.org/auth/ormauth adapts the Lemmego ORM, and `lemmego gen
// auth-adapter --orm gorm` (or bun) writes an adapter for GORM or Bun.
//
// Sign somebody in with Attempt, and return its error — every refusal is one
// *CredentialsError, answered as a 422 on the login field:
//
//	if err := auth.Attempt(c, in.Email, in.Password, auth.Remember(in.Remember)); err != nil {
//	    return err
//	}
//
// Protect a route with Protected, read the signed-in user with UserAs, sign
// in an identity verified some other way with LoginAs, and sign out with
// Logout. LoggedIn, LoginFailed and LoggedOut are dispatched as typed events.
package auth
