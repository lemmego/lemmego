package oauth2_test

import (
	"testing"

	"lemmego.org/oauth2"
	"lemmego.org/oauth2/storetest"
)

func TestMemoryStoreSatisfiesTheContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) oauth2.Store {
		return oauth2.NewMemoryStore()
	})
}
