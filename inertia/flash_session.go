package inertia

import (
	"context"
	"encoding/gob"

	"lemmego.org/app"
	"lemmego.org/session"
)

// Session keys for what one request leaves for the next.
const (
	flashSessionKey        = "_inertia.flash"
	errorsSessionKey       = "_inertia.errors"
	clearHistorySessionKey = "_inertia.clear_history"
)

func init() {
	// The session encodes with gob, which must know the concrete type behind
	// an interface value.
	gob.Register(map[string]any{})
}

// defaultFlashProvider keeps flash data and validation errors in the
// application's session when it has one, and in memory otherwise.
//
// The session is the only store that works as Inertia needs: a flash set
// before a redirect is read by the request the redirect lands on, which may
// be served by another instance, and a login renews the session id between
// the two. The in-memory store keys by a "sessionID" context value nothing
// sets, so behind a session it held nothing and every flash was dropped.
func defaultFlashProvider(a app.App) FlashProvider {
	if sess, ok := app.Lookup[*session.Session](a); ok && sess != nil {
		return NewSessionFlash(sess)
	}
	return NewFlash()
}

// NewSessionFlash is a FlashProvider over the request's session. The session
// middleware must run before Inertia's, which it does when the session
// provider is listed first.
func NewSessionFlash(sess *session.Session) FlashProvider {
	return &sessionFlash{sess: sess}
}

type sessionFlash struct{ sess *session.Session }

func (p *sessionFlash) FlashErrors(ctx context.Context, errors ValidationErrors) error {
	return p.put(ctx, errorsSessionKey, map[string]any(errors))
}

func (p *sessionFlash) GetErrors(ctx context.Context) (ValidationErrors, error) {
	values, _ := p.pop(ctx, errorsSessionKey).(map[string]any)
	if len(values) == 0 {
		return nil, nil
	}
	return ValidationErrors(values), nil
}

func (p *sessionFlash) Flash(ctx context.Context, flash Flash) error {
	return p.put(ctx, flashSessionKey, map[string]any(flash))
}

func (p *sessionFlash) GetFlash(ctx context.Context) (Flash, error) {
	values, _ := p.pop(ctx, flashSessionKey).(map[string]any)
	if len(values) == 0 {
		return Flash{}, nil
	}
	return Flash(values), nil
}

func (p *sessionFlash) ShouldClearHistory(ctx context.Context) (bool, error) {
	clear, _ := p.pop(ctx, clearHistorySessionKey).(bool)
	return clear, nil
}

func (p *sessionFlash) FlashClearHistory(ctx context.Context) error {
	return p.put(ctx, clearHistorySessionKey, true)
}

// put and pop do nothing for a request the session middleware did not load:
// scs panics on such a context, and a request with no session has nothing to
// carry and nowhere to find it.
func (p *sessionFlash) put(ctx context.Context, key string, value any) (err error) {
	defer func() {
		if recover() != nil {
			err = nil
		}
	}()
	p.sess.Put(ctx, key, value)
	return nil
}

func (p *sessionFlash) pop(ctx context.Context, key string) (value any) {
	defer func() {
		if recover() != nil {
			value = nil
		}
	}()
	return p.sess.Pop(ctx, key)
}
