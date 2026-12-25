package auth

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"golang.org/x/crypto/bcrypt"
	"lemmego.org/shared"
)

// mapUsers is a Users over a map from email to account.
type mapUsers map[string]Account

func (m mapUsers) ByID(_ context.Context, id string) (Account, error) {
	for _, account := range m {
		if account.ID == id {
			return account, nil
		}
	}
	return Account{}, fmt.Errorf("%w: %q", ErrUserNotFound, id)
}

func (m mapUsers) ByLogin(_ context.Context, login string) (Account, error) {
	if account, ok := m[login]; ok {
		return account, nil
	}
	return Account{}, fmt.Errorf("%w: %q", ErrUserNotFound, login)
}

// Every refused Attempt — an email nobody has, a wrong password, an account
// with no password — spends one bcrypt comparison at the cost a real
// account's hash has, and returns the same error: so neither the time nor
// the answer says which emails have accounts.
func TestEveryRefusedAttemptTakesOneComparisonAndOneAnswer(t *testing.T) {
	t.Setenv("BCRYPT_ROUNDS", "5")
	hash, err := bcrypt.GenerateFromPassword([]byte("right"), 5)
	if err != nil {
		t.Fatal(err)
	}
	users := mapUsers{
		"ada@example.com":   {ID: "1", PasswordHash: string(hash), User: &testUser{ID: "1"}},
		"grace@example.com": {ID: "2", User: &testUser{ID: "2"}}, // signed up with GitHub
	}
	for _, tc := range []struct{ name, login, password string }{
		{"no account", "nobody@example.com", "right"},
		{"a wrong password", "ada@example.com", "wrong"},
		{"an account with no password", "grace@example.com", "right"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count, costs := countComparisons(t)
			a := &Auth{users: users}
			err := a.Attempt(newCheckContext(nil, nil), tc.login, tc.password)
			if !errors.Is(err, ErrInvalidCredentials) {
				t.Fatalf("Attempt = %v; want ErrInvalidCredentials", err)
			}
			var verrs shared.ValidationErrors
			if !errors.As(err, &verrs) || verrs["email"][0] != DefaultCredentialsMessage {
				t.Fatalf("Attempt's error is the validation errors %v; want the message on email", verrs)
			}
			if *count != 1 || (*costs)[0] != 5 {
				t.Fatalf("made %d comparisons at costs %v; want one at 5", *count, *costs)
			}
		})
	}
}

// A store that cannot answer is not a refused sign-in: it is a 503, and no
// comparison is spent pretending otherwise.
func TestAttemptReportsAStoreThatCannotAnswer(t *testing.T) {
	a := &Auth{users: failingUsers{}}
	err := a.Attempt(newCheckContext(nil, nil), "ada@example.com", "x")
	var down *UserStoreUnavailableError
	if !errors.As(err, &down) {
		t.Fatalf("Attempt = %v; want a UserStoreUnavailableError", err)
	}
	if err := (&Auth{users: LoaderUsers(nil)}).Attempt(newCheckContext(nil, nil), "a", "b"); !errors.Is(err, ErrNoLogin) {
		t.Fatalf("Attempt over a UserLoader = %v; want ErrNoLogin", err)
	}
	if err := (&Auth{users: failingUsers{}}).Attempt(newCheckContext(nil, nil), "a", "b", Remember(true)); !errors.Is(err, ErrRememberUnavailable) {
		t.Fatalf("Remember(true) with no store = %v; want ErrRememberUnavailable", err)
	}
}

type failingUsers struct{}

func (failingUsers) ByID(context.Context, string) (Account, error) {
	return Account{}, errors.New("connection refused")
}

func (failingUsers) ByLogin(context.Context, string) (Account, error) {
	return Account{}, errors.New("connection refused")
}

// Using signs in through another population's Users than the provider's.
func TestAttemptUsingAnotherUsers(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("right"), 4)
	if err != nil {
		t.Fatal(err)
	}
	owners := mapUsers{"owner@example.com": {ID: "owner:1", PasswordHash: string(hash), User: &testUser{ID: "owner:1"}}}
	a := &Auth{users: mapUsers{}}
	c := newCheckContext(nil, nil)
	if err := a.Attempt(c, "owner@example.com", "right"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("Attempt through the provider's Users = %v; want refused", err)
	}
	if err := a.Attempt(c, "owner@example.com", "right", Using(owners)); err != nil {
		t.Fatalf("Attempt with Using(owners) = %v", err)
	}
	if id, _ := UserID(c); id != "owner:1" {
		t.Fatalf("signed in as %q; want owner:1", id)
	}
}

// brokenRemember is a RememberStore whose Save fails, as with no
// remember_tokens table.
type brokenRemember struct{ RememberStore }

func (brokenRemember) Save(context.Context, RememberToken) error {
	return errors.New("no such table: remember_tokens")
}

// A remember-me token that cannot be stored fails the sign-in before anybody
// is signed in, rather than returning an error behind a live session.
func TestAnUnstorableRememberTokenSignsNobodyIn(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("right"), 4)
	if err != nil {
		t.Fatal(err)
	}
	a := &Auth{users: mapUsers{"ada@example.com": {ID: "1", PasswordHash: string(hash), User: &testUser{ID: "1"}}}, remember: brokenRemember{}}
	c := newCheckContext(nil, nil)
	if err := a.Attempt(c, "ada@example.com", "right", Remember(true)); err == nil {
		t.Fatal("Attempt succeeded with a store that cannot keep the token")
	}
	if id, ok := UserID(c); ok {
		t.Fatalf("the failed sign-in left %q signed in", id)
	}
}
