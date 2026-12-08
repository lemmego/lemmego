// Package tasker bridges Lemmego AI agents into background jobs. It relies on
// tasker middleware so provider credentials and registered agent definitions
// stay in the worker process instead of being serialized into job payloads.
package tasker

import (
	"context"

	"lemmego.org/ai"
	"lemmego.org/tasker"
)

type runtimeContextKey struct{}

// RuntimeMiddleware makes a configured AI runtime available to queued jobs
// running in the current process. Install it during application startup, after
// registering the AI provider and before starting queue workers. A nil runtime
// returns nil so optional AI configuration can leave the middleware disabled.
func RuntimeMiddleware(runtime *ai.Runtime) tasker.JobMiddleware {
	if runtime == nil {
		return nil
	}
	return func(ctx context.Context, _ tasker.Job, _ []byte, next func(context.Context) error) error {
		if ctx == nil {
			ctx = context.Background()
		}
		return next(context.WithValue(ctx, runtimeContextKey{}, runtime))
	}
}

// RuntimeFromContext returns the runtime injected by RuntimeMiddleware.
func RuntimeFromContext(ctx context.Context) (*ai.Runtime, bool) {
	if ctx == nil {
		return nil, false
	}
	runtime, ok := ctx.Value(runtimeContextKey{}).(*ai.Runtime)
	return runtime, ok && runtime != nil
}
