package client

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var (
	// ErrInvalidState means the state was altered, signed with another key,
	// or is not one NewState made.
	ErrInvalidState = errors.New("oauth2 client: invalid state")

	// ErrExpiredState means the state was genuine but the user took longer
	// than its lifetime to come back.
	ErrExpiredState = errors.New("oauth2 client: state expired")

	// ErrNoSecret means no key was given. A state signed with an empty key
	// could be forged by anyone.
	ErrNoSecret = errors.New("oauth2 client: a secret is required")
)

// envelope is what a state carries: the caller's data, its expiry, and a
// nonce so two states for the same data differ.
type envelope struct {
	Data    json.RawMessage `json:"d"`
	Expires int64           `json:"e"`
	Nonce   string          `json:"n"`
}

// NewState signs data — which workspace and user an authorization is for —
// into an OAuth state parameter valid for ttl. The callback that receives it
// is usually reached without the session that started the flow (on another
// host, after a third party's redirect), so the state has to prove itself:
// an unsigned one lets anyone attach their account to someone else's
// workspace.
func NewState(secret []byte, data any, ttl time.Duration) (string, error) {
	if len(secret) == 0 {
		return "", ErrNoSecret
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	payload, _ := json.Marshal(envelope{Data: encoded, Expires: time.Now().Add(ttl).Unix(), Nonce: base64.RawURLEncoding.EncodeToString(nonce)})
	body := base64.RawURLEncoding.EncodeToString(payload)
	return body + "." + sign(secret, body), nil
}

// ReadState verifies a state NewState made and decodes its data into into.
func ReadState(secret []byte, state string, into any) error {
	if len(secret) == 0 {
		return ErrNoSecret
	}
	body, signature, found := strings.Cut(state, ".")
	if !found || !hmac.Equal([]byte(sign(secret, body)), []byte(signature)) {
		return ErrInvalidState
	}
	payload, err := base64.RawURLEncoding.DecodeString(body)
	var parsed envelope
	if err != nil || json.Unmarshal(payload, &parsed) != nil {
		return ErrInvalidState
	}
	if time.Now().Unix() > parsed.Expires {
		return ErrExpiredState
	}
	return json.Unmarshal(parsed.Data, into)
}

func sign(secret []byte, body string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("oauth2-client-state:" + body))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
