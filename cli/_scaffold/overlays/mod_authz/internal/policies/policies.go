// Package policies holds the authorization rules.
//
// One place rather than scattered through the handlers, for a reason worth
// stating: a rule written at its call site is a rule nobody can review. With
// them here, "who may edit this" is answerable by reading one file.
package policies

import (
	"github.com/lemmego/lemmego/internal/models"
	"lemmego.org/app"
	"lemmego.org/authz"
)

// An ability is a value: its name, "<resource>.<verb>" so they sort by
// resource, and its rule. A handler asks it directly —
// policies.ProfileUpdate.Authorize(c, user) — and handing it anything but a
// *models.User does not compile. The name still works where a string is
// wanted (authz.Gated, authz.Owns), and defining a name twice panics at
// startup rather than enforcing one of the two depending on file order.
//
// The types are inferred from the function, so the body is fully typed: no
// assertions, no `any`.
//
// Ownership compares the record against the signed-in user and costs no extra
// query — which is the point. A policy that loaded a row to decide whether
// you may see a row you already have is a query per permission check, and
// permission checks are not rare.
var ProfileUpdate = authz.Define("profile.update",
	func(c app.Context, user *models.User, target *models.User) authz.Decision {
		if user.ID == target.ID {
			return authz.Allow()
		}
		// The reason reaches the reader, so it is written for them rather
		// than for a log. authz ships translations for its own refusals;
		// this one is the application's and is English until it is given a
		// key.
		return authz.Deny("you can only edit your own profile")
	})

// Register is handed the registry at boot, for what is not an ability of its
// own: a Before hook that decides ahead of every rule (an administrator, a
// suspended account) and observers. Abilities defined above need no
// registration.
func Register(r *authz.Registry) {
	// authz.Before(r, func(c app.Context, user *models.User) (authz.Decision, bool) {
	// 	if user.IsAdmin {
	// 		return authz.Allow(), true
	// 	}
	// 	return authz.Decision{}, false
	// })
}
