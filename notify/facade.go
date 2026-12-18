package notify

import (
	"context"
	"errors"
	"sync/atomic"
)

// ErrNoNotifier reports that nothing has been registered yet, which in
// practice means notify.Provider is missing from the provider list.
var ErrNoNotifier = errors.New("notify: no notifier is installed")

var (
	global   atomic.Pointer[Notifier]
	resolver atomic.Pointer[func(context.Context) (*Notifier, bool)]
)

// SetGlobal installs the process-wide notifier the package-level functions
// fall back to when their context names no application. Provider calls it;
// an application normally should not.
func SetGlobal(n *Notifier) { global.Store(n) }

// Global returns the installed process-wide notifier, or nil.
func Global() *Notifier { return global.Load() }

// SwapGlobal installs n only if the process-wide notifier is old, reporting
// whether it did. Provider uses it so an application sharing its process
// neither replaces another's notifier nor removes one that is not its own.
func SwapGlobal(old, n *Notifier) bool { return global.CompareAndSwap(old, n) }

// SetContextResolver installs how the package-level functions find the
// notifier of the application a context belongs to: fn returns it (nil when
// that application has none) and whether ctx belongs to an application at
// all. This package cannot import the application (see deps_test.go), so
// notify/provider installs it from its init; there is one for the whole
// process and it is the same function whichever application installed it.
func SetContextResolver(fn func(context.Context) (*Notifier, bool)) {
	if fn == nil {
		resolver.Store(nil)
		return
	}
	resolver.Store(&fn)
}

// From returns the notifier of the application ctx belongs to, and whether
// ctx belongs to one. The notifier is nil when that application has none.
func From(ctx context.Context) (*Notifier, bool) {
	if ctx == nil {
		return nil, false
	}
	if fn := resolver.Load(); fn != nil {
		return (*fn)(ctx)
	}
	return nil, false
}

// notifierFor is the notifier a package-level call uses: the one of the
// application ctx belongs to, which is what keeps two applications in one
// process (two tests in parallel) apart, and the process-wide one only for a
// context that belongs to no application.
func notifierFor(ctx context.Context) *Notifier {
	if n, ok := From(ctx); ok {
		return n
	}
	return Global()
}

// Send delivers a notification through the notifier of the application ctx
// belongs to (see From), or the process-wide one.
//
// Call it after the transaction that caused the notification has committed,
// never inside it: a broadcast fired inside one arrives before the row is
// visible, so a client that refetches finds nothing — and if the transaction
// then rolls back, somebody has been told about something that does not
// exist.
func Send(ctx context.Context, to Notifiable, n Notification) error {
	notifier := notifierFor(ctx)
	if notifier == nil {
		return ErrNoNotifier
	}
	return notifier.Send(ctx, to, n)
}

// SendTo delivers one notification to many recipients.
func SendTo(ctx context.Context, recipients []Notifiable, n Notification) error {
	notifier := notifierFor(ctx)
	if notifier == nil {
		return ErrNoNotifier
	}
	return notifier.SendTo(ctx, recipients, n)
}
