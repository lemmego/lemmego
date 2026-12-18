package utils

import (
	"os"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// unsetEnv removes a variable for the length of one test, restoring it after.
// t.Setenv first, so the original value is what Cleanup puts back.
func unsetEnv(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
}

func costOf(t *testing.T, rounds ...int) int {
	t.Helper()
	hash, err := Bcrypt("secret", rounds...)
	if err != nil {
		t.Fatalf("Bcrypt: %v", err)
	}
	cost, err := bcrypt.Cost([]byte(hash))
	if err != nil {
		t.Fatalf("bcrypt.Cost(%q): %v", hash, err)
	}
	if !BcryptMatches(hash, "secret") {
		t.Fatalf("hash %q does not match the password it was made from", hash)
	}
	return cost
}

func TestBcryptUsesBcryptRoundsFromTheEnvironment(t *testing.T) {
	t.Setenv(BcryptRoundsEnv, "4")
	if got := costOf(t); got != 4 {
		t.Fatalf("cost with BCRYPT_ROUNDS=4 = %d, want 4", got)
	}
	t.Setenv(BcryptRoundsEnv, " 5 ")
	if got := costOf(t); got != 5 {
		t.Fatalf("cost with BCRYPT_ROUNDS=\" 5 \" = %d, want 5", got)
	}
}

func TestBcryptDefaultsToTenWhenBcryptRoundsIsAbsent(t *testing.T) {
	unsetEnv(t, BcryptRoundsEnv)
	if got := costOf(t); got != 10 {
		t.Fatalf("cost with BCRYPT_ROUNDS unset = %d, want 10", got)
	}
}

// Clamped rather than handed to bcrypt as it is: bcrypt quietly turns a cost
// below 4 into 10, so BCRYPT_ROUNDS=1 would have made a suite slower, and one
// above 31 is an error on every hash.
func TestBcryptRoundsClampsOutOfRangeValues(t *testing.T) {
	for value, want := range map[string]int{
		"0":   bcrypt.MinCost,
		"1":   bcrypt.MinCost,
		"-3":  bcrypt.MinCost,
		"31":  bcrypt.MaxCost,
		"32":  bcrypt.MaxCost,
		"100": bcrypt.MaxCost,
	} {
		t.Setenv(BcryptRoundsEnv, value)
		got, err := BcryptRounds()
		if err != nil {
			t.Fatalf("BcryptRounds() with %q: %v", value, err)
		}
		if got != want {
			t.Errorf("BcryptRounds() with %q = %d, want %d", value, got, want)
		}
	}

	t.Setenv(BcryptRoundsEnv, "1")
	if got := costOf(t); got != bcrypt.MinCost {
		t.Fatalf("cost with BCRYPT_ROUNDS=1 = %d, want %d", got, bcrypt.MinCost)
	}
}

func TestBcryptRoundsRefusesAValueThatIsNotANumber(t *testing.T) {
	for _, value := range []string{"", "ten", "4.5"} {
		t.Setenv(BcryptRoundsEnv, value)
		if _, err := Bcrypt("secret"); err == nil || !strings.Contains(err.Error(), BcryptRoundsEnv) {
			t.Errorf("Bcrypt with BCRYPT_ROUNDS=%q: err = %v, want one naming %s", value, err, BcryptRoundsEnv)
		}
	}
}

func TestBcryptExplicitRoundsWin(t *testing.T) {
	t.Setenv(BcryptRoundsEnv, "4")
	if got := costOf(t, 6); got != 6 {
		t.Fatalf("cost with rounds 6 and BCRYPT_ROUNDS=4 = %d, want 6", got)
	}
	// And they win over a value that would otherwise be an error.
	t.Setenv(BcryptRoundsEnv, "ten")
	if got := costOf(t, 5); got != 5 {
		t.Fatalf("cost with rounds 5 and BCRYPT_ROUNDS=ten = %d, want 5", got)
	}
}

// A hash made at one cost still verifies after BCRYPT_ROUNDS changes: the
// cost is in the hash.
func TestBcryptMatchesIgnoresBcryptRounds(t *testing.T) {
	hash, err := Bcrypt("secret", 5)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(BcryptRoundsEnv, "12")
	if !BcryptMatches(hash, "secret") {
		t.Fatal("a cost-5 hash stopped matching with BCRYPT_ROUNDS=12")
	}
}
