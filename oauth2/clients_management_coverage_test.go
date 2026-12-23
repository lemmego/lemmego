package oauth2

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"lemmego.org/app"
)

func TestClientManagementCreatesListsAndRevokesOnlyOwnedClients(t *testing.T) {
	h := newHarness(t)
	var shown ClientsData
	p := &Provider{server: h.server, ClientsView: func(_ io.Writer, data ClientsData) error {
		shown = data
		return nil
	}}
	session := newTestSession(map[string]any{sessionFormToken: "token-1"})

	create, createResponse := newOAuthWebContext(http.MethodPost, "/oauth/clients", url.Values{
		"_oauth_form": {"token-1"}, "name": {"  Field Console  "},
		"redirect_uri": {"https://console.example.test/oauth/callback"},
	}, session)
	create.Set(ownerKey, "owner-1")
	if err := p.createClient(create); err != nil {
		t.Fatal(err)
	}
	if createResponse.Code != http.StatusFound || createResponse.Header().Get("Location") != "/oauth/clients" {
		t.Fatalf("create response status=%d location=%q", createResponse.Code, createResponse.Header().Get("Location"))
	}
	clientID, _ := session.get(sessionNewClientID).(string)
	secret, _ := session.get(sessionNewSecret).(string)
	if clientID == "" || secret == "" {
		t.Fatalf("confidential client one-time values missing: id=%q secret-set=%t", clientID, secret != "")
	}
	created, err := h.store.Client(ctxOf(t), clientID)
	if err != nil {
		t.Fatal(err)
	}
	if created.Name != "Field Console" || created.UserID != "owner-1" || !created.Confidential || created.SecretHash == secret {
		t.Fatalf("created client = %#v", created)
	}

	show, showResponse := newOAuthWebContext(http.MethodGet, "/oauth/clients", nil, session)
	show.Set(ownerKey, "owner-1")
	show.Set("_token", "csrf-value")
	if err := p.showClients(show); err != nil {
		t.Fatal(err)
	}
	if showResponse.Code != http.StatusOK || len(shown.Clients) != 1 || shown.Clients[0].ID != clientID ||
		shown.NewClientID != clientID || shown.NewSecret != secret || shown.CSRFToken != "csrf-value" || shown.FormToken != "token-1" {
		t.Fatalf("clients page status=%d data=%#v", showResponse.Code, shown)
	}
	if session.get(sessionNewClientID) != nil || session.get(sessionNewSecret) != nil {
		t.Fatal("refreshing the management page would show the secret again")
	}

	revoke, revokeResponse := newOAuthWebContext(http.MethodPost, "/oauth/clients/revoke", url.Values{
		"_oauth_form": {"token-1"}, "client_id": {clientID},
	}, session)
	revoke.Set(ownerKey, "owner-1")
	if err := p.revokeClient(revoke); err != nil {
		t.Fatal(err)
	}
	if revokeResponse.Code != http.StatusFound || revokeResponse.Header().Get("Location") != "/oauth/clients" {
		t.Fatalf("revoke response status=%d location=%q", revokeResponse.Code, revokeResponse.Header().Get("Location"))
	}
	revoked, err := h.store.Client(ctxOf(t), clientID)
	if err != nil || !revoked.Revoked {
		t.Fatalf("revoked client = %#v, err=%v", revoked, err)
	}
}

func TestClientManagementValidationAndOwnershipFailuresRenderSafeMessages(t *testing.T) {
	for _, tc := range []struct {
		name  string
		form  url.Values
		owner string
		want  string
	}{
		{"stale form", url.Values{"name": {"Web"}, "redirect_uri": {"https://app.example.test/cb"}}, "owner-1", "no longer valid"},
		{"missing name", url.Values{"_oauth_form": {"token"}, "redirect_uri": {"https://app.example.test/cb"}}, "owner-1", "name is required"},
		{"long name", url.Values{"_oauth_form": {"token"}, "name": {strings.Repeat("x", 256)}, "redirect_uri": {"https://app.example.test/cb"}}, "owner-1", "too long"},
		{"missing redirect", url.Values{"_oauth_form": {"token"}, "name": {"Web"}}, "owner-1", "redirect URI is required"},
		{"unsafe redirect", url.Values{"_oauth_form": {"token"}, "name": {"Web"}, "redirect_uri": {"javascript:alert(1)"}}, "owner-1", "redirect"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			var shown ClientsData
			p := &Provider{server: h.server, ClientsView: func(_ io.Writer, data ClientsData) error {
				shown = data
				return nil
			}}
			session := newTestSession(map[string]any{sessionFormToken: "token"})
			ctx, response := newOAuthWebContext(http.MethodPost, "/oauth/clients", tc.form, session)
			ctx.Set(ownerKey, tc.owner)
			if err := p.createClient(ctx); err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusOK || !strings.Contains(shown.Error, tc.want) {
				t.Fatalf("status=%d page error=%q, want %q", response.Code, shown.Error, tc.want)
			}
		})
	}

	t.Run("missing server", func(t *testing.T) {
		p := &Provider{}
		cases := []struct {
			name string
			call func(app.Context) error
		}{
			{"index", p.showClients},
			{"create", p.createClient},
			{"revoke", p.revokeClient},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ctx, response := newOAuthWebContext(http.MethodPost, "/oauth/clients", url.Values{}, newTestSession(nil))
				if err := tc.call(ctx); err != nil {
					t.Fatal(err)
				}
				if response.Code != http.StatusInternalServerError {
					t.Fatalf("missing server status = %d", response.Code)
				}
			})
		}
	})

	t.Run("missing owner is treated as a wiring error", func(t *testing.T) {
		h := newHarness(t)
		p := &Provider{server: h.server}
		ctx, _ := newOAuthWebContext(http.MethodPost, "/oauth/clients", url.Values{"_oauth_form": {"token"}}, newTestSession(map[string]any{sessionFormToken: "token"}))
		if err := p.createClient(ctx); err == nil || !strings.Contains(err.Error(), "no resource owner") {
			t.Fatalf("create without owner error = %v", err)
		}
	})
}

func TestClientManagementDoesNotRevealForeignOrUnknownClientIDs(t *testing.T) {
	h := newHarness(t)
	if err := h.store.CreateClient(ctxOf(t), &Client{ID: "private-id", UserID: "another-owner", Name: "Private"}); err != nil {
		t.Fatal(err)
	}
	var shown ClientsData
	p := &Provider{server: h.server, ClientsView: func(_ io.Writer, data ClientsData) error {
		shown = data
		return nil
	}}
	for _, clientID := range []string{"private-id", "does-not-exist"} {
		t.Run(clientID, func(t *testing.T) {
			ctx, response := newOAuthWebContext(http.MethodPost, "/oauth/clients/revoke", url.Values{
				"_oauth_form": {"token"}, "client_id": {clientID},
			}, newTestSession(map[string]any{sessionFormToken: "token"}))
			ctx.Set(ownerKey, "owner-1")
			if err := p.revokeClient(ctx); err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusOK {
				t.Fatalf("response status = %d, want an inline error page", response.Code)
			}
			if shown.Error != "No such client." {
				t.Fatalf("ownership failure message = %q", shown.Error)
			}
		})
	}
}
