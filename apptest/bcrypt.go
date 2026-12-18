package apptest

import (
	"os"

	"lemmego.org/config"
	"lemmego.org/utils"
)

// TestBcryptRounds is the bcrypt cost a test binary importing apptest hashes
// passwords at, unless BCRYPT_ROUNDS is already set: bcrypt's minimum, as
// Laravel's phpunit.xml sets it.
//
// A hash at the production cost of 10 takes tens of milliseconds, and a route
// suite that signs a user up in every test spent most of its time there. The
// cost protects a stolen database, which a test does not have.
const TestBcryptRounds = "4"

// init fills in BCRYPT_ROUNDS for the test binary, before any test runs, so a
// fixture hashed ahead of New is cheap too.
//
// Only when the variable is absent: config's init has already loaded
// .env.test (or .env, when there is no .env.test) without overwriting the
// shell, so a value from any of those wins. The check on UnderTest keeps a
// program that imports apptest for some other reason at its configured cost.
func init() {
	if !config.UnderTest() {
		return
	}
	if _, ok := os.LookupEnv(utils.BcryptRoundsEnv); !ok {
		_ = os.Setenv(utils.BcryptRoundsEnv, TestBcryptRounds)
	}
}
