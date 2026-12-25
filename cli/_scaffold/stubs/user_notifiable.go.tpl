package models

import "strconv"

// NotifiableKey makes *User a notification recipient:
//
//	err := notify.Send(c, user, notifications.Welcome{Name: user.Name})
//
// The pair is (kind, id) so one notifications table holds rows for users,
// teams and anything else without a column per type; the id is the user's
// as auth carries it, a decimal string.
//
// Nothing else is needed for mail: the mail channel sends to the Email
// field, with Name as the display name. Implement MailAddress() to choose
// another address — an unconfirmed one, say, as no route at all.
func (u *User) NotifiableKey() (string, string) { return "user", strconv.FormatUint(u.ID, 10) }
