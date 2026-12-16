package netguard_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"lemmego.org/netguard"
)

func TestCheckRefusesEveryNonPublicAddress(t *testing.T) {
	for _, address := range []string{
		"127.0.0.1", "::1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "fd00::1",
		"169.254.169.254", "fe80::1", "0.0.0.0", "100.64.0.1", "224.0.0.1",
		"::ffff:127.0.0.1", "::ffff:169.254.169.254", "::ffff:100.64.0.1", "::ffff:198.18.0.1", "64:ff9b::7f00:1", "240.0.0.1",
	} {
		if err := netguard.Check(netip.MustParseAddr(address)); !errors.Is(err, netguard.ErrForbiddenAddress) {
			t.Errorf("%s: err = %v, want ErrForbiddenAddress", address, err)
		}
	}
	for _, address := range []string{"93.184.216.34", "1.1.1.1", "2606:4700::1111"} {
		if err := netguard.Check(netip.MustParseAddr(address)); err != nil {
			t.Errorf("%s is public: err = %v", address, err)
		}
	}
}

func TestCheckURLRefusesWhatItCanSeeWithoutDialling(t *testing.T) {
	for raw, want := range map[string]error{
		"https://example.com/mcp":        nil,
		"http://example.com/mcp":         netguard.ErrInvalidURL,
		"ftp://example.com":              netguard.ErrInvalidURL,
		"/relative":                      netguard.ErrInvalidURL,
		"https://user:pass@example.com":  netguard.ErrInvalidURL,
		"https://localhost:8080/mcp":     netguard.ErrForbiddenAddress,
		"https://api.localhost/mcp":      netguard.ErrForbiddenAddress,
		"https://169.254.169.254/latest": netguard.ErrForbiddenAddress,
		"https://[::ffff:10.0.0.1]/mcp":  netguard.ErrForbiddenAddress,
	} {
		if err := netguard.CheckURL(raw, netguard.Options{}); !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", raw, err, want)
		}
	}
	if err := netguard.CheckURL("http://localhost:8080", netguard.Options{AllowHTTP: true, AllowPrivateNetworks: true}); err != nil {
		t.Errorf("local development: err = %v", err)
	}
}

// httptest listens on loopback: the stand-in for a service on your own
// network, reached by address and by a name that resolves to it.
func TestTheClientNeverConnectsToYourOwnNetwork(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("secret")) }))
	defer server.Close()
	byName := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)

	guarded := netguard.Client(netguard.Options{AllowHTTP: true})
	for _, target := range []string{server.URL, byName} {
		response, err := guarded.Get(target)
		if err == nil {
			response.Body.Close()
			t.Fatalf("%s: connected, want refused", target)
		}
		if !errors.Is(err, netguard.ErrForbiddenAddress) {
			t.Errorf("%s: err = %v, want ErrForbiddenAddress", target, err)
		}
	}

	open := netguard.Client(netguard.Options{AllowHTTP: true, AllowPrivateNetworks: true})
	response, err := open.Get(server.URL)
	if err != nil {
		t.Fatalf("with private networks allowed: %v", err)
	}
	response.Body.Close()
}

func TestTheClientFollowsARedirectOnlyWithinItsOrigin(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("elsewhere")) }))
	defer elsewhere.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, elsewhere.URL, http.StatusFound)
		case "/here":
			http.Redirect(w, r, "/landed", http.StatusFound)
		default:
			_, _ = w.Write([]byte("landed"))
		}
	}))
	defer server.Close()
	client := netguard.Client(netguard.Options{AllowHTTP: true, AllowPrivateNetworks: true})

	response, err := client.Get(server.URL + "/here")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.Request.URL.Path != "/landed" {
		t.Errorf("a same-origin redirect stopped at %s", response.Request.URL)
	}
	response, err = client.Get(server.URL + "/away")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusFound {
		t.Errorf("a redirect to another origin was followed: status %d at %s", response.StatusCode, response.Request.URL)
	}
}
