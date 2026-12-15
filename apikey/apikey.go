// Package apikey lets your users call your API with keys they create:
// long random strings, shown once, stored only as a hash, scoped (usually
// to a tenant), limited to abilities such as "read" or "write", revocable,
// and remembering when they were last used.
//
// A key reads "<prefix>_<lookup>_<secret>". The lookup part finds the row;
// the whole key is compared against its stored SHA-256 hash in constant
// time. A key is long and random, so a fast hash is the right one: a slow
// password hash would only slow every API call down.
//
// Middleware authenticates a request by its Authorization: Bearer key and
// puts the key on the request; Require refuses a key without an ability.
// sqlstore keeps keys in the application's own database.
package apikey

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	// ErrNotFound means no key matches: unknown, mistyped or deleted.
	ErrNotFound = errors.New("apikey: no such key")
	// ErrRevoked means the key existed and was revoked.
	ErrRevoked = errors.New("apikey: the key was revoked")
	// ErrMalformed means the string is not a key this package made.
	ErrMalformed = errors.New("apikey: not a key")
)

// Key is a stored key: everything but the secret itself.
type Key struct {
	// ID is assigned by the store.
	ID    int64  `json:"id"`
	Scope string `json:"scope"`
	Name  string `json:"name"`
	// Lookup is the key's public middle part, unique, shown to the user
	// so they can tell their keys apart ("fsk_k3j9…").
	Lookup    string   `json:"lookup"`
	Hash      string   `json:"-"`
	Abilities []string `json:"abilities"`
	// CreatedBy is who created it, for the user's own records.
	CreatedBy  string     `json:"created_by,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// Can is whether the key holds an ability.
func (k Key) Can(ability string) bool { return slices.Contains(k.Abilities, ability) }

// Active is whether the key may be used: not revoked.
func (k Key) Active() bool { return k.RevokedAt == nil }

// Store keeps keys.
type Store interface {
	// Create stores a key, setting its ID and, when zero, its CreatedAt.
	Create(ctx context.Context, key *Key) error
	// Find is the key with a lookup, revoked or not, or ErrNotFound.
	Find(ctx context.Context, lookup string) (*Key, error)
	// List is a scope's keys, newest first, revoked ones included.
	List(ctx context.Context, scope string) ([]Key, error)
	// Revoke marks a scope's key revoked; ErrNotFound if there is none.
	Revoke(ctx context.Context, scope string, id int64, at time.Time) error
	// Touch records that a key was used.
	Touch(ctx context.Context, id int64, at time.Time) error
}

var prefixPattern = regexp.MustCompile(`^[a-z][a-z0-9]{0,15}$`)

var lookupEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// New makes a key: the plaintext to show the user once, and the Key to
// store. The prefix ("fsk", "acme": lowercase letters and digits, no "_")
// tells a leaked key's origin at a glance, and lets secret scanners find it.
func New(prefix, scope, name string, abilities []string) (string, Key, error) {
	if !prefixPattern.MatchString(prefix) {
		return "", Key{}, fmt.Errorf("apikey: prefix %q must be up to 16 lowercase letters and digits", prefix)
	}
	lookupBytes, secretBytes := make([]byte, 10), make([]byte, 24)
	if _, err := rand.Read(lookupBytes); err != nil {
		return "", Key{}, err
	}
	if _, err := rand.Read(secretBytes); err != nil {
		return "", Key{}, err
	}
	lookup := lookupEncoding.EncodeToString(lookupBytes)
	plaintext := prefix + "_" + lookup + "_" + lookupEncoding.EncodeToString(secretBytes)
	return plaintext, Key{Scope: scope, Name: name, Lookup: lookup, Hash: hash(plaintext),
		Abilities: slices.Clone(abilities), CreatedAt: time.Now().UTC()}, nil
}

func hash(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// LookupOf is a plaintext key's lookup part, or ErrMalformed.
func LookupOf(plaintext string) (string, error) {
	parts := strings.Split(plaintext, "_")
	if len(parts) < 3 {
		return "", ErrMalformed
	}
	lookup := parts[len(parts)-2]
	if len(lookup) != 16 {
		return "", ErrMalformed
	}
	return lookup, nil
}

// Verify finds the key a plaintext names and checks it: ErrMalformed,
// ErrNotFound when no key matches it exactly, ErrRevoked when it was
// revoked.
func Verify(ctx context.Context, store Store, plaintext string) (*Key, error) {
	lookup, err := LookupOf(plaintext)
	if err != nil {
		return nil, err
	}
	key, err := store.Find(ctx, lookup)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(hash(plaintext)), []byte(key.Hash)) != 1 {
		return nil, ErrNotFound
	}
	if !key.Active() {
		return nil, ErrRevoked
	}
	return key, nil
}

// MemoryStore keeps keys in memory, for tests.
type MemoryStore struct {
	mu   sync.Mutex
	keys []Key
	next int64
}

// NewMemoryStore is an empty in-memory store.
func NewMemoryStore() *MemoryStore { return &MemoryStore{} }

var _ Store = (*MemoryStore)(nil)

func (s *MemoryStore) Create(_ context.Context, key *Key) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	key.ID = s.next
	if key.CreatedAt.IsZero() {
		key.CreatedAt = time.Now().UTC()
	}
	s.keys = append(s.keys, *key)
	return nil
}

func (s *MemoryStore) Find(_ context.Context, lookup string) (*Key, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, key := range s.keys {
		if key.Lookup == lookup {
			found := key
			return &found, nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) List(_ context.Context, scope string) ([]Key, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := []Key{}
	for i := len(s.keys) - 1; i >= 0; i-- {
		if s.keys[i].Scope == scope {
			keys = append(keys, s.keys[i])
		}
	}
	return keys, nil
}

func (s *MemoryStore) Revoke(_ context.Context, scope string, id int64, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.keys {
		if s.keys[i].ID == id && s.keys[i].Scope == scope {
			if s.keys[i].RevokedAt == nil {
				revoked := at.UTC()
				s.keys[i].RevokedAt = &revoked
			}
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemoryStore) Touch(_ context.Context, id int64, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.keys {
		if s.keys[i].ID == id {
			used := at.UTC()
			s.keys[i].LastUsedAt = &used
		}
	}
	return nil
}
