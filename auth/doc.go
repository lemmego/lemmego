// Package auth is authentication: it signs users in, by session or bearer
// token, and tells a handler who is making the request. For deciding what that
// user may do — authorization — see lemmego.org/authz.
//
// Protect a route with auth.Protected, read the signed-in user with
// auth.UserAs, and sign somebody in with auth.Login once their password is
// checked.
package auth
