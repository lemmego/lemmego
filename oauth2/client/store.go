package client

import (
	"context"
	"errors"
)

// TokenStore is where an application keeps one connection's tokens: usually
// a row of its integrations table. Load returns ErrNoToken, or a nil Token,
// when there is none.
type TokenStore interface {
	Load(ctx context.Context) (*Token, error)
	Save(ctx context.Context, token *Token) error
}

// Locker is a TokenStore that can keep two processes from refreshing the
// same connection at once. Providers that rotate refresh tokens (Atlassian,
// Linear) invalidate the old one on use, so the loser of an unguarded race
// is left holding a dead token and the connection breaks. Implement it with
// a cache lock when more than one process serves the application.
type Locker interface {
	Lock(ctx context.Context) (unlock func(), err error)
}

// AccessToken is a usable access token for the connection in store,
// refreshing and saving it first when it has expired or is about to. With
// a Locker store, the token is read again under the lock, so a refresh
// another process just made is used rather than repeated.
func (c *Config) AccessToken(ctx context.Context, store TokenStore) (string, error) {
	token, err := load(ctx, store)
	if err != nil {
		return "", err
	}
	if token.Fresh(c.skew()) {
		return token.AccessToken, nil
	}
	if locker, ok := store.(Locker); ok {
		unlock, err := locker.Lock(ctx)
		if err != nil {
			return "", err
		}
		defer unlock()
		if token, err = load(ctx, store); err != nil {
			return "", err
		}
		if token.Fresh(c.skew()) {
			return token.AccessToken, nil
		}
	}
	return c.refreshInto(ctx, store, token)
}

func (c *Config) refreshInto(ctx context.Context, store TokenStore, token *Token) (string, error) {
	fresh, err := c.Refresh(ctx, token.RefreshToken)
	if err != nil {
		return "", err
	}
	if fresh.RefreshToken == "" {
		fresh.RefreshToken = token.RefreshToken
	}
	if err := store.Save(ctx, fresh); err != nil {
		return "", err
	}
	return fresh.AccessToken, nil
}

func load(ctx context.Context, store TokenStore) (*Token, error) {
	token, err := store.Load(ctx)
	if err != nil {
		return nil, err
	}
	if token == nil {
		return nil, ErrNoToken
	}
	return token, nil
}

// IsNoToken reports whether err means the connection has no token.
func IsNoToken(err error) bool { return errors.Is(err, ErrNoToken) }
