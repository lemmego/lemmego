package config

import "context"

// contextKey is the key an application's configuration is stored under.
type contextKey struct{}

// NewContext returns a copy of ctx carrying c.
//
// An application puts its own configuration on every context it hands out —
// each request's, each queued job's, each command's — through
// app.ContextWithApp, which calls this. Call it yourself only where you build a
// context outside the application: a test exercising a model hook directly,
// say, which wants the hook to see a particular setting.
func NewContext(ctx context.Context, c Configuration) context.Context {
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, contextKey{}, c)
}

// FromContext returns the configuration of the application ctx belongs to.
//
// It is how code that has only a context.Context reads a setting: an ORM hook
// such as BeforeCreate, a job's Handle, a scheduled job, a command's RunE.
//
//	func (u *User) BeforeCreate(ctx context.Context) error {
//	    cfg, _ := config.FromContext(ctx)
//	    u.IsTester = cfg.Bool("app.test_mode")
//	    return nil
//	}
//
// When ctx carries no configuration — context.Background(), or a context
// built outside any application — it returns an empty Configuration and
// false, never nil, so a read reports its fallback rather than panicking.
// Check the boolean when an absent configuration is a mistake worth
// reporting rather than a default worth taking.
func FromContext(ctx context.Context) (Configuration, bool) {
	if ctx != nil {
		if c, ok := ctx.Value(contextKey{}).(Configuration); ok && c != nil {
			return c, true
		}
	}
	return New(), false
}
