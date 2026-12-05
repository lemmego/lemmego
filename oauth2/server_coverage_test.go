package oauth2

import (
	"crypto/rsa"
	"path/filepath"
	"testing"
	"time"
)

func TestServerConstructionOptionsAndScopeAllowlist(t *testing.T) {
	h := newHarness(t)
	cfg := h.server.Config()
	clock := newClock()
	server, err := NewServer(cfg, h.store, nil,
		WithKeys(StaticKeySource{Keys: []*rsa.PrivateKey{sharedTestKey(t)}}),
		WithClock(clock.Now),
		WithLimiter(Unlimited()),
	)
	if err != nil {
		t.Fatal(err)
	}
	if server.Config() != cfg || server.Store() != h.store || server.Keyring() == nil {
		t.Fatal("server getters did not return the configured server dependencies")
	}
	if _, ok := server.limiter.(unlimited); !ok {
		t.Fatalf("limiter type = %T, want explicit unlimited limiter", server.limiter)
	}
	clock.Advance(2 * time.Minute)
	if !server.now().Equal(clock.Now()) {
		t.Fatalf("server clock = %v, want %v", server.now(), clock.Now())
	}

	server.TokensCan(map[string]string{"audit": "Read the audit log"})
	if description, ok := server.ScopeDescription("audit"); !ok || description != "Read the audit log" {
		t.Fatalf("scope description = %q, found=%t", description, ok)
	}
	if _, ok := server.ScopeDescription("missing"); ok {
		t.Fatal("unknown scope unexpectedly had a description")
	}

	client := &Client{Scopes: Scopes{"read", "audit"}}
	if got, err := server.validateScopes(client, nil); err != nil || !got.Equal(client.Scopes) {
		t.Fatalf("empty requested scope = %v, err=%v", got, err)
	}
	if got, err := server.validateScopes(client, Scopes{"audit"}); err != nil || !got.Equal(Scopes{"audit"}) {
		t.Fatalf("registered scope = %v, err=%v", got, err)
	}
	if _, err := server.validateScopes(client, Scopes{"unknown"}); err == nil || oauthErrorCode(err) != ErrCodeInvalidScope {
		t.Fatalf("unknown scope error = %v", err)
	}
	if _, err := server.validateScopes(client, Scopes{Wildcard}); err == nil || oauthErrorCode(err) != ErrCodeInvalidScope {
		t.Fatalf("third-party wildcard error = %v", err)
	}
	client.FirstParty = true
	if _, err := server.validateScopes(client, Scopes{Wildcard}); err != nil {
		t.Fatalf("first-party wildcard scope: %v", err)
	}
	if _, err := server.validateScopes(client, Scopes{"write"}); err == nil || oauthErrorCode(err) != ErrCodeInvalidScope {
		t.Fatalf("scope outside client grant error = %v", err)
	}
}

func TestNewServerLoadsConfiguredKeyFilesAndReportsMissingKeys(t *testing.T) {
	dir := t.TempDir()
	key, err := GenerateKey(2048)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteKey(dir, key); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.KeysPath = dir
	cfg.Scopes = map[string]string{}
	server, err := NewServer(cfg, NewMemoryStore(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if server.Keyring() == nil {
		t.Fatal("configured key files were not loaded")
	}

	cfg.KeysPath = filepath.Join(t.TempDir(), "missing")
	if _, err := NewServer(cfg, NewMemoryStore(), nil); err == nil {
		t.Fatal("a serving server without keys was constructed")
	}
}

func TestLocalIssuerDetectionIsCaseInsensitiveAndExactToLoopbackMarkers(t *testing.T) {
	for _, issuer := range []string{
		"http://localhost:8080", "http://127.0.0.1", "http://[::1]", "http://0.0.0.0",
		"https://LOCALHOST.example.test",
	} {
		if !isLocalIssuer(issuer) {
			t.Errorf("isLocalIssuer(%q) = false", issuer)
		}
	}
	for _, issuer := range []string{"https://auth.example.test", "https://192.168.1.2"} {
		if isLocalIssuer(issuer) {
			t.Errorf("isLocalIssuer(%q) = true", issuer)
		}
	}
}
