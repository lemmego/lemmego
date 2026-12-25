package provider_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/app"
	"lemmego.org/auth"
	"lemmego.org/broadcast"
	bprovider "lemmego.org/broadcast/provider"
)

// broadcast.Publish and PublishAs find the hub through the request's
// context and reach a subscriber; a context that belongs to no application
// and no installed hub is refused by name.
func TestPublishReachesASubscriberThroughTheRequestContext(t *testing.T) {
	p := &bprovider.Provider{Configure: origins("https://example.com")}
	engine := app.Configure()
	engine.WithMiddlewares([]app.Handler{func(c app.Context) error {
		auth.SetSubject(c, "42")
		return c.Next()
	}})
	engine.WithProviders([]app.Provider{p})
	engine.WithRoutes([]app.RouteCallback{func(a app.App) {
		a.Router().Post("/publish", func(c app.Context) error {
			if err := broadcast.Publish(c, broadcast.UserChannel("42"), postUpdated{ID: "9", Title: "typed"}); err != nil {
				return err
			}
			return broadcast.PublishAs(c, broadcast.UserChannel("42"), "demo.message", map[string]string{"text": "hi"})
		})
	}})
	server := httptest.NewServer(engine.Handler())
	t.Cleanup(server.Close)
	t.Cleanup(func() { p.Hub().Close() })

	response, reader := openStream(t, server, "private-user.42")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("stream status %d", response.StatusCode)
	}
	if frame := nextFrame(t, reader); frame.Kind != broadcast.FrameReady {
		t.Fatalf("first frame %q", frame.Kind)
	}
	request, _ := http.NewRequest(http.MethodPost, server.URL+"/publish", nil)
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publish answered %d", resp.StatusCode)
	}
	for _, want := range []string{"postUpdated", "demo.message"} {
		frame := nextFrame(t, reader)
		if frame.Kind != broadcast.FrameEvent || frame.Event.Name != want {
			t.Fatalf("got %q %q, want the %s event", frame.Kind, frame.Event.Name, want)
		}
	}

	broadcast.SetGlobal(nil)
	if err := broadcast.Publish(context.Background(), "x", postUpdated{}); !errors.Is(err, broadcast.ErrNoBroadcaster) {
		t.Fatalf("a publish with nothing installed = %v, want ErrNoBroadcaster", err)
	}
	reserved, _ := broadcast.NewEvent("lemmego:presence", nil)
	if err := p.Hub().Publish(context.Background(), "x", reserved); !errors.Is(err, broadcast.ErrBadEvent) {
		t.Fatalf("a reserved event name = %v, want ErrBadEvent", err)
	}
}
