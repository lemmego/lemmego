package models

import "strconv"

// PrincipalKind and PrincipalKey make *User a tenancy.Principal, so the
// tenancy provider can ask whether the signed-in person belongs to the tenant
// a request names.
//
// In its own file rather than user.go, so regenerating the model does not
// lose it.
//
// Kind exists because membership is a different query for each population: a
// bare key would be ambiguous, and user 42 and sysadmin 42 are different
// people. Return "sysadmin" from a separate type if you add platform staff
// who can reach every tenant; do not overload this one.
func (u *User) PrincipalKind() string { return "user" }

// PrincipalKey identifies the user within that population: the id as auth
// carries it, a decimal string.
func (u *User) PrincipalKey() string { return strconv.FormatUint(u.ID, 10) }
