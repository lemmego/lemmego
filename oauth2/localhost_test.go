package oauth2

import (
	"errors"
	"testing"
)

// With the flag off, "localhost" is an ordinary host name: http to it is
// refused, as RFC 8252 section 8.3 recommends.
func TestLocalhostIsNotLoopbackByDefault(t *testing.T) {
	h := newHarness(t)
	if err := h.server.ValidateRedirectURI("http://localhost:3000/callback"); err == nil {
		t.Error("http://localhost was accepted with LoopbackLocalhost off")
	}
	if h.server.redirectMatches([]string{"http://localhost/callback"}, "http://localhost:51234/callback") {
		t.Error("the any-port match applied to localhost with LoopbackLocalhost off")
	}
}

func TestLoopbackLocalhostAcceptsLocalhostOnAnyPort(t *testing.T) {
	h := newHarness(t, func(cfg *Config) { cfg.LoopbackLocalhost = true })

	for _, uri := range []string{
		"http://localhost/callback",
		"http://localhost:3000/callback",
		"http://LOCALHOST:3000/callback",
		"http://127.0.0.1/callback", // the literal still works
	} {
		if err := h.server.ValidateRedirectURI(uri); err != nil {
			t.Errorf("ValidateRedirectURI(%q) = %v", uri, err)
		}
	}

	// RFC 8252 section 7.3: the client cannot know its port in advance.
	if !h.server.redirectMatches([]string{"http://localhost/callback"}, "http://localhost:51234/callback") {
		t.Error("a registered http://localhost did not match the same path on another port")
	}

	// Everything but the port must still match, and the name must still be
	// exactly localhost.
	for _, requested := range []string{
		"http://localhost:51234/other",
		"http://localhost.evil.example:51234/callback",
		"https://localhost:51234/callback",
		"http://127.0.0.1:51234/callback",
		"http://evil.example@localhost:51234/callback",
	} {
		if h.server.redirectMatches([]string{"http://localhost/callback"}, requested) {
			t.Errorf("http://localhost/callback matched %q", requested)
		}
	}

	// Names that read as localhost to a person and resolve elsewhere.
	for _, uri := range []string{
		"http://localhost.evil.example/callback",
		"http://localhost@evil.example/callback",
		"http://evil.example@localhost/callback",
		"http://localhost./callback",
	} {
		if err := h.server.ValidateRedirectURI(uri); err == nil {
			t.Errorf("ValidateRedirectURI(%q) accepted a host that is not localhost", uri)
		}
	}

	// https://localhost.evil.example is a legitimate https URI on someone
	// else's host — but it is not loopback, so it gets no port leniency.
	if h.server.redirectMatches([]string{"https://localhost.evil.example/callback"}, "https://localhost.evil.example:8443/callback") {
		t.Error("https://localhost.evil.example was treated as loopback")
	}
}

// The flag reaches the authorization endpoint, not only registration.
func TestLoopbackLocalhostAppliesAtAuthorize(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		h := newHarness(t, func(cfg *Config) { cfg.LoopbackLocalhost = enabled })
		client := h.publicClient("cli", GrantAuthorizationCode)
		client.RedirectURIs = []string{"http://localhost/callback"}
		if err := h.store.UpdateClient(ctxOf(t), client); err != nil {
			t.Fatal(err)
		}

		params := authorizeParams(client, "read")
		params.Set("redirect_uri", "http://localhost:49152/callback")
		_, err := h.server.ParseAuthorizeRequest(ctxOf(t), params)

		var redirect *RedirectError
		switch {
		case enabled && err != nil:
			t.Errorf("enabled: authorize = %v", err)
		case !enabled && (err == nil || errors.As(err, &redirect)):
			t.Errorf("disabled: authorize = %v, want a rendered redirect_uri mismatch", err)
		}
	}

}
