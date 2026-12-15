package webhook

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The address is checked when the connection is made, after DNS: a name
// that passes ValidateURL but resolves to a private address is refused
// there. Here the client is asked for a loopback server directly, past
// ValidateURL, as a name resolving to it would arrive.
func TestTheDialRefusesAPrivateAddress(t *testing.T) {
	reached := false
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer server.Close()

	_, err := Sender{AllowHTTP: true}.client().Get(server.URL)
	if !errors.Is(err, ErrForbiddenAddress) {
		t.Errorf("err = %v, want ErrForbiddenAddress", err)
	}
	if reached {
		t.Error("the loopback server was reached")
	}
	if _, err := (Sender{AllowHTTP: true, AllowPrivateNetworks: true}).client().Get(server.URL); err != nil {
		t.Errorf("with private networks allowed: %v", err)
	}
}
