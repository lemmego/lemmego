package auth

import (
	"errors"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// countComparisons replaces the bcrypt comparison with a counting one for
// the test, and records the cost of every hash compared.
func countComparisons(t *testing.T) (count *int, costs *[]int) {
	t.Helper()
	count, costs = new(int), new([]int)
	previous := compareHashAndPassword
	compareHashAndPassword = func(hash, password []byte) error {
		*count++
		if cost, err := bcrypt.Cost(hash); err == nil {
			*costs = append(*costs, cost)
		}
		return previous(hash, password)
	}
	t.Cleanup(func() { compareHashAndPassword = previous })
	return count, costs
}

// Every failed login spends one bcrypt comparison, whether or not an account
// has the username: a login that answered "no such account" without one was
// measurably faster than one that compared a password, and so said which
// accounts exist.
func TestEveryFailedLoginComparesAPassword(t *testing.T) {
	t.Setenv("BCRYPT_ROUNDS", "5")
	user := testLoginUser(t)
	var noUser *User
	for _, tc := range []struct {
		name     string
		provider UserProvider
		username string
		password string
		want     error
	}{
		{"no account", nil, "nobody@example.com", "password", ErrUsernameMismatch},
		{"no account, as a typed nil", noUser, "nobody@example.com", "password", ErrUsernameMismatch},
		{"another account's username", user, "nobody@example.com", "password", ErrUsernameMismatch},
		{"a wrong password", user, user.Email, "wrong", ErrPasswordMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count, costs := countComparisons(t)
			a := &Auth{jwtSecret: []byte("secret")}
			result := a.Login(nil, tc.provider, tc.username, tc.password)
			if !errors.Is(result.Err, tc.want) {
				t.Fatalf("Login = %v, want %v", result.Err, tc.want)
			}
			if *count != 1 {
				t.Fatalf("made %d password comparisons, want 1", *count)
			}
			// With no account, the decoy is hashed at the cost new
			// passwords get, which is what a real account's costs.
			if tc.provider != user && ((*costs)[0] != 5) {
				t.Fatalf("compared against a hash of cost %v, want BCRYPT_ROUNDS, 5", *costs)
			}
		})
	}
}
