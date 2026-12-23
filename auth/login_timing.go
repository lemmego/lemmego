package auth

import (
	"reflect"
	"sync"

	"golang.org/x/crypto/bcrypt"
	"lemmego.org/utils"
)

// compareHashAndPassword is bcrypt's comparison, a variable so a test can
// count the comparisons a login makes.
var compareHashAndPassword = bcrypt.CompareHashAndPassword

// decoyHashes holds a hash of a password nobody types, one per bcrypt cost,
// made the first time a login needs it.
var decoyHashes sync.Map // int -> []byte

// spendAComparison compares password against a decoy hash at the cost new
// passwords are hashed at, and discards the answer.
//
// A login for an account that does not exist has no hash to compare, so it
// used to answer at once while one for a real account spent a bcrypt
// comparison first — tens of milliseconds at the default cost, which is plenty
// to tell from the outside which emails have accounts. Spending the same
// comparison on the way to "no" makes the two take the same time.
func spendAComparison(password string) {
	cost, err := utils.BcryptRounds()
	if err != nil {
		cost = utils.DefaultBcryptRounds
	}
	hash, ok := decoyHashes.Load(cost)
	if !ok {
		generated, err := bcrypt.GenerateFromPassword([]byte("a password nobody signs in with"), cost)
		if err != nil {
			return
		}
		hash, _ = decoyHashes.LoadOrStore(cost, generated)
	}
	_ = compareHashAndPassword(hash.([]byte), []byte(password))
}

// isNilProvider reports whether provider is nil or a typed nil — a
// (*models.User)(nil) a repository returned with its not-found error, which
// is non-nil as an interface and panics on its first method call.
func isNilProvider(provider UserProvider) bool {
	if provider == nil {
		return true
	}
	value := reflect.ValueOf(provider)
	switch value.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return value.IsNil()
	}
	return false
}
