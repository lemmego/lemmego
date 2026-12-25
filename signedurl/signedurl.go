// Package signedurl makes links that prove they were issued by this
// application and have not been altered or outlived their expiry: an email
// verification link, an unsubscribe link, a one-off download — and the
// middleware that refuses one which does not verify.
//
// The signature covers the path and every query parameter, so changing any
// of them invalidates the link. It does not cover the scheme or host: a
// proxy that rewrites Host, or a link opened on another of the application's
// hosts, must not break a link that is otherwise intact. Bind the host into
// the path or a parameter when it matters.
package signedurl

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"lemmego.org/app"
)

const (
	// ExpiresParam and SignatureParam are the query parameters Sign adds.
	ExpiresParam   = "expires"
	SignatureParam = "signature"
)

var (
	// ErrNoSecret means no key was given to sign or verify with. A link
	// signed with an empty key could be forged by anyone.
	ErrNoSecret = errors.New("signedurl: a secret is required")

	// ErrInvalid means the link was altered, signed with another key, or
	// carries no signature.
	ErrInvalid = errors.New("signedurl: invalid signature")

	// ErrExpired means the link was intact but is past its expiry.
	ErrExpired = errors.New("signedurl: link expired")
)

// Sign returns rawURL with an expiry and a signature added. An existing
// expires or signature parameter is replaced.
func Sign(rawURL string, secret []byte, expiresAt time.Time) (string, error) {
	if len(secret) == 0 {
		return "", ErrNoSecret
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	query := parsed.Query()
	query.Del(SignatureParam)
	query.Set(ExpiresParam, strconv.FormatInt(expiresAt.Unix(), 10))
	parsed.RawQuery = query.Encode()
	query.Set(SignatureParam, signature(secret, parsed.EscapedPath(), parsed.RawQuery))
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

// Verify checks a request's URL: intact, signed with secret, and not past
// its expiry at now.
func Verify(r *http.Request, secret []byte, now time.Time) error {
	if len(secret) == 0 {
		return ErrNoSecret
	}
	query := r.URL.Query()
	given := query.Get(SignatureParam)
	if given == "" {
		return ErrInvalid
	}
	query.Del(SignatureParam)
	expected := signature(secret, r.URL.EscapedPath(), query.Encode())
	if !hmac.Equal([]byte(given), []byte(expected)) {
		return ErrInvalid
	}
	expires, err := strconv.ParseInt(query.Get(ExpiresParam), 10, 64)
	if err != nil {
		return ErrInvalid
	}
	if now.Unix() > expires {
		return ErrExpired
	}
	return nil
}

// Middleware refuses a request whose URL Verify rejects with 403. secret is
// read per request, so a key loaded after the routes are registered is still
// used. Expiry is judged by the application's clock (c.Now()), so a test can
// travel past it.
func Middleware(secret func() []byte) app.Handler {
	return func(c app.Context) error {
		if err := Verify(c.Request(), secret(), c.Now()); err != nil {
			return c.Forbidden(err)
		}
		return c.Next()
	}
}

// signature is the HMAC-SHA256 of the path and the encoded query, which
// url.Values.Encode sorts by key so parameter order cannot matter.
func signature(secret []byte, path, query string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(path))
	mac.Write([]byte{'?'})
	mac.Write([]byte(query))
	return hex.EncodeToString(mac.Sum(nil))
}
