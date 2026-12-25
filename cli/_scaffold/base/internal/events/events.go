// Package events holds this application's events: plain structs, one per
// thing that happened. The type is the subscription — a listener of
// UserRegistered hears every UserRegistered dispatched:
//
//	if err := event.Dispatch(c, events.UserRegistered{Name: user.Name, Email: user.Email}); err != nil {
//		return err
//	}
//
// Listeners are registered in internal/listeners. Dispatch returns their
// errors, joined.
package events

// UserRegistered is dispatched when somebody creates an account.
type UserRegistered struct {
	Name  string
	Email string
}
