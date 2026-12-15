// Package audit keeps a record of who did what to which record, and when:
// a teammate deleting a board, changing a setting, granting a role.
//
// An Entry is written once and never changed; a Store keeps them in order
// and lists them newest first, scoped (typically to a tenant), filtered by
// actor, action or subject. sqlstore keeps them in the application's own
// database; NewMemoryStore is for tests.
//
// What to record, and when, is the application's: call Append where an
// action succeeds, with the fields it changed (Diff finds them).
package audit

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultLimit is how many entries List returns when Query.Limit is 0.
	DefaultLimit = 50
	// MaxLimit is the most List returns at once, whatever Query.Limit asks.
	MaxLimit = 200
)

// ErrNoAction means an entry was given no action. An entry that says
// nothing about what happened is not worth keeping.
var ErrNoAction = errors.New("audit: an entry needs an action")

// Actor is who did it: a kind ("user", "api_key", "system"), an id and the
// name they had then, kept so the log still reads after they are gone.
type Actor struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Subject is what it was done to, with the label it had then.
type Subject struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Change is one field's value before and after.
type Change struct {
	From any `json:"from"`
	To   any `json:"to"`
}

// Entry is one recorded action.
type Entry struct {
	// ID is assigned by the store, increasing; it is the cursor for paging.
	ID int64 `json:"id"`
	// Scope partitions the log, usually by tenant. Empty is a scope too.
	Scope   string  `json:"scope"`
	Actor   Actor   `json:"actor"`
	Action  string  `json:"action"`
	Subject Subject `json:"subject"`
	// Changes are the fields the action changed. Diff finds them.
	Changes   map[string]Change `json:"changes,omitempty"`
	Metadata  map[string]any    `json:"metadata,omitempty"`
	IP        string            `json:"ip,omitempty"`
	UserAgent string            `json:"user_agent,omitempty"`
	// At is when it happened; Append sets it to now when zero.
	At time.Time `json:"at"`
}

// Query selects entries from one scope, newest first. Empty fields do not
// filter.
type Query struct {
	Scope   string
	ActorID string
	// ActionPrefix matches an action exactly or by a dotted prefix:
	// "feedback" matches "feedback" and "feedback.deleted", not "feedbacks".
	ActionPrefix string
	SubjectType  string
	SubjectID    string
	// Before returns entries with an ID below it: the ID of the last entry
	// of the previous page. 0 starts from the newest.
	Before int64
	Limit  int
}

// Store keeps entries.
type Store interface {
	// Append stores an entry, setting its ID and, when zero, its At.
	Append(ctx context.Context, entry *Entry) error
	// List returns entries matching a query, newest first.
	List(ctx context.Context, query Query) ([]Entry, error)
	// Prune removes entries older than before, across scopes, and returns
	// how many it removed.
	Prune(ctx context.Context, before time.Time) (int64, error)
}

// PageSize is the page size a query asks for, bounded to MaxLimit.
func (q Query) PageSize() int {
	switch {
	case q.Limit <= 0:
		return DefaultLimit
	case q.Limit > MaxLimit:
		return MaxLimit
	default:
		return q.Limit
	}
}

// MatchesAction is whether an action falls under a prefix, as
// Query.ActionPrefix filters.
func MatchesAction(action, prefix string) bool {
	return prefix == "" || action == prefix || strings.HasPrefix(action, prefix+".")
}

// Diff is the fields whose values differ between before and after, with
// both values. A field in only one map counts as changed from or to nil.
// Values are compared by their JSON form, so 1 and 1.0, or a []any and a
// []string of the same items, are the same.
func Diff(before, after map[string]any) map[string]Change {
	changes := map[string]Change{}
	for key, from := range before {
		if to, ok := after[key]; !ok || !sameValue(from, to) {
			changes[key] = Change{From: from, To: after[key]}
		}
	}
	for key, to := range after {
		if _, ok := before[key]; !ok && to != nil {
			changes[key] = Change{From: nil, To: to}
		}
	}
	return changes
}

func sameValue(a, b any) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}
	left, errLeft := json.Marshal(a)
	right, errRight := json.Marshal(b)
	if errLeft != nil || errRight != nil {
		return false
	}
	var l, r any
	_ = json.Unmarshal(left, &l)
	_ = json.Unmarshal(right, &r)
	return reflect.DeepEqual(l, r)
}

// MemoryStore keeps entries in memory, for tests.
type MemoryStore struct {
	mu      sync.Mutex
	entries []Entry
	next    int64
	now     func() time.Time
}

// NewMemoryStore is an empty in-memory store.
func NewMemoryStore() *MemoryStore { return &MemoryStore{now: time.Now} }

var _ Store = (*MemoryStore)(nil)

func (s *MemoryStore) Append(_ context.Context, entry *Entry) error {
	if strings.TrimSpace(entry.Action) == "" {
		return ErrNoAction
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	entry.ID = s.next
	if entry.At.IsZero() {
		entry.At = s.now().UTC()
	}
	s.entries = append(s.entries, *entry)
	return nil
}

func (s *MemoryStore) List(_ context.Context, query Query) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var matched []Entry
	for i := len(s.entries) - 1; i >= 0 && len(matched) < query.PageSize(); i-- {
		e := s.entries[i]
		if e.Scope != query.Scope || (query.Before > 0 && e.ID >= query.Before) ||
			(query.ActorID != "" && e.Actor.ID != query.ActorID) || !MatchesAction(e.Action, query.ActionPrefix) ||
			(query.SubjectType != "" && e.Subject.Type != query.SubjectType) ||
			(query.SubjectID != "" && e.Subject.ID != query.SubjectID) {
			continue
		}
		matched = append(matched, e)
	}
	return matched, nil
}

func (s *MemoryStore) Prune(_ context.Context, before time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.entries[:0]
	var removed int64
	for _, e := range s.entries {
		if e.At.Before(before) {
			removed++
			continue
		}
		kept = append(kept, e)
	}
	s.entries = kept
	return removed, nil
}
