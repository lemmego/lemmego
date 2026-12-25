// Package ormauth is auth.Users over the Lemmego ORM: the application's user
// model, found on the request's connection, with nothing for the model to
// implement.
//
//	&auth.Provider{Users: ormauth.Users[models.User]()}
//
// It finds a user by primary key for the identifier a credential carries,
// and by the email column for a sign-in, comparing against the password
// column; Login and Password name other columns. The key is read in its own
// type — an integer, a string, or a type implementing
// encoding.TextUnmarshaler such as a UUID — from the model's ORM metadata, so
// the id in a session needs no parsing by hand.
//
// auth never imports the ORM; this package is the adapter between them.
package ormauth

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"unsafe"

	"lemmego.org/auth"
	"lemmego.org/orm"
)

// Option changes which columns Users reads.
type Option func(*columns)

type columns struct{ login, password string }

// Login names the column a sign-in is looked up by; "email" by default.
func Login(column string) Option { return func(c *columns) { c.login = column } }

// Password names the column holding the bcrypt hash; "password" by default.
func Password(column string) Option { return func(c *columns) { c.password = column } }

// Users returns the auth.Users for model T. T must have a single-column
// primary key and a string password column; a model that does not is reported
// by the first lookup.
func Users[T any](opts ...Option) *Store[T] {
	cols := columns{login: "email", password: "password"}
	for _, opt := range opts {
		opt(&cols)
	}
	return &Store[T]{cols: cols}
}

// Store is the auth.Users Users returns. It also implements auth.Identifier,
// so apptest's ActingAs and auth.LoginAs take a *T, and auth.Rehasher, so a
// raised bcrypt cost upgrades hashes as their owners sign in.
type Store[T any] struct {
	cols columns
	once sync.Once
	meta *meta
	err  error
}

// meta is what Store needs from T's metadata, worked out once.
type meta struct {
	keyColumn string
	// password is read at hashOffset, a plain string field reached without
	// a pointer, or through hashIndex by reflection otherwise.
	hashOffset uintptr
	direct     bool
	hashIndex  []int
}

func (s *Store[T]) metadata() (*meta, error) {
	s.once.Do(func() {
		info, err := orm.ModelInfoFor[T]()
		if err != nil {
			s.err = err
			return
		}
		s.meta, s.err = describe(info, s.cols)
	})
	return s.meta, s.err
}

// describe is the non-generic part of reading T's metadata.
func describe(info *orm.ModelInfo, cols columns) (*meta, error) {
	if len(info.PrimaryKeys) != 1 {
		return nil, fmt.Errorf("ormauth: %s needs a single-column primary key, and it has %d", info.Type, len(info.PrimaryKeys))
	}
	if _, ok := info.ByColumn[cols.login]; !ok {
		return nil, fmt.Errorf("ormauth: %s has no %q column to sign in by; name another with ormauth.Login", info.Type, cols.login)
	}
	hash, ok := info.ByColumn[cols.password]
	if !ok {
		return nil, fmt.Errorf("ormauth: %s has no %q column holding the password hash; name another with ormauth.Password", info.Type, cols.password)
	}
	if hash.Type.Kind() != reflect.String {
		return nil, fmt.Errorf("ormauth: %s's %q column is a %s; the password hash must be a string", info.Type, cols.password, hash.Type)
	}
	m := &meta{keyColumn: info.PrimaryKeys[0].Column, hashIndex: hash.Index}
	// The offset of a field reached through embedded structs held by
	// value, so ByID reads the hash without reflection on every request.
	t, offset, direct := info.Type, uintptr(0), true
	for _, i := range hash.Index {
		if t.Kind() != reflect.Struct {
			direct = false
			break
		}
		f := t.Field(i)
		offset += f.Offset
		t = f.Type
	}
	m.hashOffset, m.direct = offset, direct && t.Kind() == reflect.String
	return m, nil
}

// hash reads the password hash of row, a *T.
func (m *meta) hash(p unsafe.Pointer, row any) string {
	if m.direct {
		return *(*string)(unsafe.Add(p, m.hashOffset))
	}
	return reflect.ValueOf(row).Elem().FieldByIndex(m.hashIndex).String()
}

// ByID finds the user whose primary key id names. An id that is not a key
// is auth.ErrUserNotFound, as a missing row is.
func (s *Store[T]) ByID(ctx context.Context, id string) (auth.Account, error) {
	m, err := s.metadata()
	if err != nil {
		return auth.Account{}, err
	}
	key, err := orm.ParseKey[T](id)
	if err != nil {
		return auth.Account{}, notFound(err)
	}
	row, err := orm.Model[T]().Where(orm.Eq(m.keyColumn, key)).First(ctx)
	if err != nil {
		return auth.Account{}, notFound(err)
	}
	return auth.Account{ID: id, PasswordHash: m.hash(unsafe.Pointer(row), row), User: row}, nil
}

// ByLogin finds the user whose login column holds login.
func (s *Store[T]) ByLogin(ctx context.Context, login string) (auth.Account, error) {
	m, err := s.metadata()
	if err != nil {
		return auth.Account{}, err
	}
	row, err := orm.Model[T]().Where(orm.Eq(s.cols.login, login)).First(ctx)
	if err != nil {
		return auth.Account{}, notFound(err)
	}
	id, err := orm.FormatKey(row)
	if err != nil {
		return auth.Account{}, err
	}
	return auth.Account{ID: id, PasswordHash: m.hash(unsafe.Pointer(row), row), User: row}, nil
}

// IDOf reports the primary key of a *T or a T, as auth.Identifier asks.
func (s *Store[T]) IDOf(user any) (string, bool) {
	var row *T
	switch u := user.(type) {
	case *T:
		row = u
	case T:
		row = &u
	default:
		return "", false
	}
	if row == nil {
		return "", false
	}
	id, err := orm.FormatKey(row)
	return id, err == nil && id != ""
}

// Rehash replaces the password hash of the user with id, as auth.Rehasher
// asks.
func (s *Store[T]) Rehash(ctx context.Context, id, hash string) error {
	m, err := s.metadata()
	if err != nil {
		return err
	}
	key, err := orm.ParseKey[T](id)
	if err != nil {
		return err
	}
	_, err = orm.Model[T]().Where(orm.Eq(m.keyColumn, key)).UpdateAll(ctx, map[string]any{s.cols.password: hash})
	return err
}

// notFound turns the ORM's missing row into auth's missing user.
func notFound(err error) error {
	if errors.Is(err, orm.ErrNotFound) {
		return fmt.Errorf("%w: %w", auth.ErrUserNotFound, err)
	}
	return err
}

var (
	_ auth.Users      = (*Store[struct{}])(nil)
	_ auth.Identifier = (*Store[struct{}])(nil)
	_ auth.Rehasher   = (*Store[struct{}])(nil)
)
