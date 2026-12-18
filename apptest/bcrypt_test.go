package apptest

import (
	"os"
	"testing"

	"golang.org/x/crypto/bcrypt"
	"lemmego.org/utils"
)

// Importing apptest makes password hashing cheap for the whole test binary,
// before any App exists, so a fixture hashed ahead of New benefits too.
func TestATestBinaryHashesAtTheMinimumCost(t *testing.T) {
	if got := os.Getenv(utils.BcryptRoundsEnv); got != TestBcryptRounds {
		t.Fatalf("BCRYPT_ROUNDS = %q in a test binary importing apptest, want %q", got, TestBcryptRounds)
	}
	hash, err := utils.Bcrypt("secret")
	if err != nil {
		t.Fatal(err)
	}
	if cost, _ := bcrypt.Cost([]byte(hash)); cost != bcrypt.MinCost {
		t.Fatalf("utils.Bcrypt cost = %d under apptest, want %d", cost, bcrypt.MinCost)
	}
}
