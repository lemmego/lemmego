package app

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
)

// errMatcher answers which error map entry handles an error. It is built once,
// when the application starts serving, so a request's error is matched with
// map lookups along its chain and no per-entry work.
//
// An entry is matched two ways, at each error in the chain from the outermost
// in, and the first error with a match answers:
//
//   - by identity, as errors.Is does: the entry is that error (an
//     app.ErrForbidden, a package's errors.New sentinel);
//   - by type, as errors.As does: the error has the entry's type, so
//     app.ErrForbidden also answers the *ForbiddenError c.Forbidden(err)
//     returns, and &PaymentError{} answers every *PaymentError.
//
// The types every errors.New and fmt.Errorf value shares are identity only:
// matching them by type answered unrelated errors through a sentinel's entry.
type errMatcher struct {
	byValue map[error]Handler
	byType  map[reflect.Type]Handler

	// entries is the map in a stable order, for errors that decide equality
	// themselves with an Is or As method — the slow path errors.Is and
	// errors.As also take.
	entries []errEntry
}

type errEntry struct {
	key     error
	handler Handler
	typed   bool // matched by type as well as identity
}

// identityOnly are the dynamic types of errors.New, fmt.Errorf and
// errors.Join values.
var identityOnly = map[reflect.Type]bool{
	reflect.TypeOf(errors.New("")):                                      true,
	reflect.TypeOf(errors.Join(errors.New(""))):                         true,
	reflect.TypeOf(fmt.Errorf("%w", errors.New(""))):                    true,
	reflect.TypeOf(fmt.Errorf("%w %w", errors.New(""), errors.New(""))): true,
}

func newErrMatcher(errMap ErrMap) *errMatcher {
	m := &errMatcher{
		byValue: make(map[error]Handler, len(errMap)),
		byType:  make(map[reflect.Type]Handler, len(errMap)),
	}
	for key, h := range errMap {
		if key == nil || h == nil {
			continue
		}
		t := reflect.TypeOf(key)
		typed := !identityOnly[t]
		m.byValue[key] = h
		m.entries = append(m.entries, errEntry{key: key, handler: h, typed: typed})
	}
	// A stable order, so two entries that both claim an error through an Is
	// or As method answer the same way on every boot.
	sort.SliceStable(m.entries, func(i, j int) bool {
		ti, tj := reflect.TypeOf(m.entries[i].key).String(), reflect.TypeOf(m.entries[j].key).String()
		if ti != tj {
			return ti < tj
		}
		return m.entries[i].key.Error() < m.entries[j].key.Error()
	})
	// Of several entries of one type, the first in that order is the type's.
	for _, e := range m.entries {
		if !e.typed {
			continue
		}
		t := reflect.TypeOf(e.key)
		if _, taken := m.byType[t]; !taken {
			m.byType[t] = e.handler
		}
	}
	return m
}

// match returns the handler for err, or nil.
func (m *errMatcher) match(err error) Handler {
	if m == nil || len(m.entries) == 0 || err == nil {
		return nil
	}
	if h := m.walk(err); h != nil {
		return h
	}
	return m.slow(err)
}

// walk visits err's chain outermost first, as errors.Is does, and answers at
// the first error with an entry: its identical entry, else its type's.
func (m *errMatcher) walk(err error) Handler {
	for err != nil {
		t := reflect.TypeOf(err)
		// A map lookup with a key whose dynamic type is not comparable
		// panics, so only comparable errors are looked up by value.
		if t.Comparable() {
			if h, ok := m.byValue[err]; ok {
				return h
			}
		}
		if h, ok := m.byType[t]; ok {
			return h
		}
		switch x := err.(type) {
		case interface{ Unwrap() error }:
			err = x.Unwrap()
		case interface{ Unwrap() []error }:
			for _, inner := range x.Unwrap() {
				if h := m.walk(inner); h != nil {
					return h
				}
			}
			return nil
		default:
			return nil
		}
	}
	return nil
}

// slow asks errors.Is and errors.As entry by entry, for an error that claims
// an entry through its own Is or As method. It runs only when the chain held
// no entry, which is the path of an error the map does not handle anyway.
func (m *errMatcher) slow(err error) Handler {
	for _, e := range m.entries {
		if errors.Is(err, e.key) {
			return e.handler
		}
	}
	for _, e := range m.entries {
		if !e.typed {
			continue
		}
		target := reflect.New(reflect.TypeOf(e.key))
		if errors.As(err, target.Interface()) {
			return e.handler
		}
	}
	return nil
}
