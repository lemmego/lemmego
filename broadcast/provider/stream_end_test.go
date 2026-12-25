package provider_test

import (
	"bytes"
	"context"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/broadcast"
	bprovider "lemmego.org/broadcast/provider"
)

// lockedBuffer is a bytes.Buffer two loggers can write to at once.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// A stream that ends — the client leaving, the server shutting down — is the
// ordinary end of an event stream, not a failed request. It must not be
// logged as one, and nothing may try to write an error status onto a
// response that has been streaming for minutes: net/http reports that as a
// superfluous WriteHeader, once per disconnect, which on a busy site is the
// whole log.
func TestAStreamThatEndsIsNotAFailedRequest(t *testing.T) {
	logs := &lockedBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	p := &bprovider.Provider{
		Configure: origins("https://example.com"),
		Config: broadcast.Config{
			AllowPublic: true,
			// Short, so heartbeats are in flight while the connections end.
			Heartbeat: 5 * time.Millisecond,
		},
	}
	engine := app.Configure()
	engine.WithProviders([]app.Provider{p})
	server := httptest.NewUnstartedServer(engine.Handler())
	server.Config.ErrorLog = log.New(logs, "", 0)
	server.Start()
	t.Cleanup(func() { p.Hub().Close() })

	open := func() *http.Response {
		request, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
			server.URL+"/broadcast/sse?channel=news", nil)
		request.Header.Set("Sec-Fetch-Site", "same-origin")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK {
			t.Fatalf("status %d", response.StatusCode)
		}
		if f := nextFrame(t, bufioReader(response)); f.Kind != broadcast.FrameReady {
			t.Fatalf("first frame %q", f.Kind)
		}
		return response
	}
	waitFor := func(want int) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for p.Hub().Stats().Connections != want {
			if time.Now().After(deadline) {
				t.Fatalf("%d connections, want %d", p.Hub().Stats().Connections, want)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	// Clients that leave.
	for range 20 {
		response := open()
		waitFor(1)
		response.Body.Close()
		waitFor(0)
	}

	// And clients still connected when the server goes.
	var responses []*http.Response
	for range 5 {
		responses = append(responses, open())
	}
	waitFor(len(responses))
	server.CloseClientConnections()
	waitFor(0)
	server.Close()
	for _, response := range responses {
		response.Body.Close()
	}

	if got := logs.String(); strings.Contains(got, "request failed") || strings.Contains(got, "superfluous") {
		t.Fatalf("an ended stream was reported as a failure:\n%s", got)
	}
}
