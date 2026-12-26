package redis_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/go-redis/redis/v8"

	"lemmego.org/broadcast"
	redisbus "lemmego.org/broadcast/bus/redis"
)

// redisAddr is a real Redis when BROADCAST_TEST_REDIS_ADDR names one, and a
// miniredis otherwise. Each test uses a prefix of its own.
func redisAddr(t *testing.T) (string, string) {
	t.Helper()
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	prefix := "presence-test-" + hex.EncodeToString(buf)
	if addr := os.Getenv("BROADCAST_TEST_REDIS_ADDR"); addr != "" {
		return addr, prefix
	}
	return miniredis.RunT(t).Addr(), prefix
}

// node is one process: a hub over its own redis bus, sharing a prefix.
func node(t *testing.T, addr, prefix string, ttl time.Duration) (*broadcast.Hub, *redisbus.Bus) {
	t.Helper()
	bus, err := redisbus.New(redisbus.Config{Addr: addr, Prefix: prefix, PresenceTTL: ttl})
	if err != nil {
		t.Fatal(err)
	}
	hub := broadcast.New(broadcast.Config{Bus: bus, Authorizer: headerAuthorizer{}})
	t.Cleanup(func() { hub.Close() })
	return hub, bus
}

type headerAuthorizer struct{}

func (headerAuthorizer) Authorize(context.Context, *http.Request, broadcast.Channel) error {
	return nil
}

func (headerAuthorizer) AuthorizePresence(_ context.Context, r *http.Request, _ broadcast.Channel) (broadcast.Member, error) {
	return broadcast.Member{ID: r.Header.Get("X-User"), Info: map[string]string{"name": r.Header.Get("X-User")}}, nil
}

// conn is a connection that records frames.
type conn struct {
	mu     sync.Mutex
	frames []broadcast.Frame
	done   chan struct{}
	once   sync.Once
}

func (c *conn) Send(_ context.Context, f broadcast.Frame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.frames = append(c.frames, f)
	return nil
}
func (c *conn) Ping(context.Context) error { return nil }
func (c *conn) Commands() <-chan broadcast.Command {
	ch := make(chan broadcast.Command)
	close(ch)
	return ch
}
func (c *conn) Close(broadcast.CloseReason) error {
	c.once.Do(func() { close(c.done) })
	return nil
}
func (c *conn) Done() <-chan struct{}                { return c.done }
func (c *conn) Capabilities() broadcast.Capabilities { return broadcast.Capabilities{} }
func (c *conn) RemoteAddr() string                   { return "127.0.0.1:1" }
func (c *conn) Protocol() string                     { return "sse" }

func (c *conn) presence() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, f := range c.frames {
		if f.Kind != broadcast.FramePresence {
			continue
		}
		var meta broadcast.PresenceMeta
		_ = json.Unmarshal(f.Meta, &meta)
		if meta.Action == broadcast.PresenceHere {
			ids := []string{}
			for _, m := range meta.Members {
				ids = append(ids, m.ID)
			}
			out = append(out, "here:"+strings.Join(ids, ","))
			continue
		}
		out = append(out, meta.Action+":"+meta.Member.ID)
	}
	return strings.Join(out, " ")
}

func (c *conn) waitFor(t *testing.T, want string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if c.presence() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("presence %q, want %q", c.presence(), want)
}

func join(t *testing.T, hub *broadcast.Hub, user string, ch broadcast.Channel) (*conn, func()) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/broadcast/sse", nil)
	r.Header.Set("X-User", user)
	admission, err := hub.Admit(context.Background(), r, []broadcast.Channel{ch})
	if err != nil {
		t.Fatalf("admitting %s: %v", user, err)
	}
	c := &conn{done: make(chan struct{})}
	served := make(chan struct{})
	go func() {
		defer close(served)
		hub.ServeAdmission(context.Background(), c, r, admission)
	}()
	return c, func() {
		c.Close(broadcast.CloseReason{})
		<-served
	}
}

// Two processes sharing one Redis see one channel's members: a member on
// either is in the other's "here", a join on one is heard on the other, a
// member with a tab on each leaves only when both have gone, and a process
// that stops without saying goodbye has its members swept and their leaving
// announced by a process still renewing.
func TestPresenceIsSharedBetweenProcessesThroughRedis(t *testing.T) {
	addr, prefix := redisAddr(t)
	const ttl = 1500 * time.Millisecond
	nodeA, _ := node(t, addr, prefix, ttl)
	nodeB, _ := node(t, addr, prefix, ttl)
	room := broadcast.Presence("room", "1")

	ada, adaGone := join(t, nodeA, "ada", room)
	defer adaGone()
	ada.waitFor(t, "here:ada", 3*time.Second)

	bob, bobGone := join(t, nodeB, "bob", room)
	bob.waitFor(t, "here:ada,bob", 3*time.Second)
	ada.waitFor(t, "here:ada join:bob", 3*time.Second)

	bobTab, bobTabGone := join(t, nodeA, "bob", room)
	bobTab.waitFor(t, "here:ada,bob", 3*time.Second)
	bobGone()
	time.Sleep(200 * time.Millisecond)
	ada.waitFor(t, "here:ada join:bob", time.Second)
	bobTabGone()
	ada.waitFor(t, "here:ada join:bob leave:bob", 3*time.Second)

	// A third process that dies: its bus goes first, so its connection's
	// goodbye cannot reach Redis.
	nodeC, busC := node(t, addr, prefix, ttl)
	cleo, cleoGone := join(t, nodeC, "cleo", room)
	cleo.waitFor(t, "here:ada,cleo", 3*time.Second)
	ada.waitFor(t, "here:ada join:bob leave:bob join:cleo", 3*time.Second)
	busC.Close()
	cleoGone()
	ada.waitFor(t, "here:ada join:bob leave:bob join:cleo leave:cleo", ttl+ttl/3+3*time.Second)

	members, err := nodeB.Presence().Members(context.Background(), room)
	if err != nil || len(members) != 1 || members[0].ID != "ada" {
		t.Fatalf("members seen from the other process: %v (%v)", members, err)
	}
}

// A bus closing under live presence connections — a process going away
// with its connections still open — leaves them for another process to sweep
// and announce, even when the bus was given a client it does not close: a
// closed bus cannot publish a leave, so it must not record one either.
func TestAClosedBusLeavesItsMembersToBeSwept(t *testing.T) {
	addr, prefix := redisAddr(t)
	const ttl = 1500 * time.Millisecond
	nodeA, _ := node(t, addr, prefix, ttl)
	room := broadcast.Presence("room", "1")
	ada, adaGone := join(t, nodeA, "ada", room)
	defer adaGone()
	ada.waitFor(t, "here:ada", 3*time.Second)

	client := goredis.NewClient(&goredis.Options{Addr: addr})
	t.Cleanup(func() { client.Close() })
	busC, err := redisbus.New(redisbus.Config{Client: client, Prefix: prefix, PresenceTTL: ttl})
	if err != nil {
		t.Fatal(err)
	}
	nodeC := broadcast.New(broadcast.Config{Bus: busC, Authorizer: headerAuthorizer{}})
	t.Cleanup(func() { nodeC.Close() })
	cleo, cleoGone := join(t, nodeC, "cleo", room)
	cleo.waitFor(t, "here:ada,cleo", 3*time.Second)
	ada.waitFor(t, "here:ada join:cleo", 3*time.Second)

	busC.Close()
	cleoGone()
	ada.waitFor(t, "here:ada join:cleo leave:cleo", ttl+ttl/3+3*time.Second)
	if _, err := busC.Leave(context.Background(), room, "anything"); !errors.Is(err, broadcast.ErrClosed) {
		t.Fatalf("a leave on a closed bus: %v, want ErrClosed", err)
	}
}
