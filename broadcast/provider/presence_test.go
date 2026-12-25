package provider_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/auth"
	"lemmego.org/broadcast"
	bprovider "lemmego.org/broadcast/provider"
)

// A Presence rule admits a subscriber and names them; with no ID the member
// is the signed-in user. Over a real event stream, the second subscriber is
// told who is here and the first hears them join.
func TestAPresenceRuleNamesTheMemberOverARealStream(t *testing.T) {
	p := &bprovider.Provider{Configure: origins("https://example.com")}
	p.Presence("presence-room.{id}", func(c app.Context, params bprovider.Params) (broadcast.Member, error) {
		subject, ok := auth.UserID(c)
		if !ok {
			return broadcast.Member{}, broadcast.ErrUnauthenticated
		}
		if params.Get("id") != "1" {
			return broadcast.Member{}, broadcast.ErrForbidden
		}
		return broadcast.Member{Info: map[string]string{"name": "user " + subject}}, nil
	})
	engine := app.Configure()
	engine.WithMiddlewares([]app.Handler{func(c app.Context) error {
		if user := c.Request().Header.Get("X-User"); user != "" {
			auth.SetSubject(c, user)
		}
		return c.Next()
	}})
	engine.WithProviders([]app.Provider{p})
	server := httptest.NewServer(engine.Handler())
	t.Cleanup(server.Close)
	t.Cleanup(func() { p.Hub().Close() })

	open := func(user, channel string) (*http.Response, func() broadcast.Frame) {
		request, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL+"/broadcast/sse?channel="+channel, nil)
		request.Header.Set("Sec-Fetch-Site", "same-origin")
		if user != "" {
			request.Header.Set("X-User", user)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { response.Body.Close() })
		_, reader := response, bufioReader(response)
		return response, func() broadcast.Frame { return nextFrame(t, reader) }
	}
	presence := func(f broadcast.Frame) string {
		if f.Kind != broadcast.FramePresence {
			return "not presence: " + string(f.Kind)
		}
		var meta struct {
			Action string `json:"action"`
			Member *struct {
				ID   string
				Info map[string]string
			} `json:"member"`
			Members []struct {
				ID   string            `json:"id"`
				Info map[string]string `json:"info"`
			} `json:"members"`
		}
		_ = json.Unmarshal(f.Meta, &meta)
		if meta.Action == "here" {
			var parts []string
			for _, m := range meta.Members {
				parts = append(parts, m.ID+"="+m.Info["name"])
			}
			return "here:" + strings.Join(parts, ",")
		}
		return meta.Action + ":" + meta.Member.ID
	}

	if response, _ := open("", "presence-room.1"); response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("an anonymous subscriber got %d, want 401", response.StatusCode)
	}
	if response, _ := open("ada", "presence-room.2"); response.StatusCode != http.StatusForbidden {
		t.Fatalf("a refused room got %d, want 403", response.StatusCode)
	}

	_, ada := open("ada", "presence-room.1")
	if f := ada(); f.Kind != broadcast.FrameReady {
		t.Fatalf("first frame %q", f.Kind)
	}
	if got := presence(ada()); got != "here:ada=user ada" {
		t.Fatalf("ada was told %s", got)
	}
	_, bob := open("bob", "presence-room.1")
	bob()
	if got := presence(bob()); got != "here:ada=user ada,bob=user bob" {
		t.Fatalf("bob was told %s", got)
	}
	if got := presence(ada()); got != "join:bob" {
		t.Fatalf("ada heard %s", got)
	}
}

// A Presence rule on a hub with nowhere to keep members fails the boot.
func TestAPresenceRuleWithoutAPresenceStoreFailsTheBoot(t *testing.T) {
	p := &bprovider.Provider{Configure: origins("https://example.com"), Bus: busWithoutPresence{}}
	p.Presence("presence-room.{id}", func(app.Context, bprovider.Params) (broadcast.Member, error) {
		return broadcast.Member{}, nil
	})
	engine := app.Configure()
	engine.WithProviders([]app.Provider{p})
	err := engine.Boot()
	if err == nil || !strings.Contains(err.Error(), "presence store") {
		t.Fatalf("boot = %v, want the missing presence store named", err)
	}
}

type busWithoutPresence struct{}

func (busWithoutPresence) Publish(context.Context, broadcast.Channel, broadcast.Event) error {
	return nil
}
func (busWithoutPresence) Subscribe(context.Context, broadcast.Channel) (<-chan broadcast.Delivery, func(), error) {
	ch := make(chan broadcast.Delivery)
	return ch, func() {}, nil
}
func (busWithoutPresence) Close() error { return nil }

func bufioReader(r *http.Response) *bufio.Reader { return bufio.NewReader(r.Body) }
