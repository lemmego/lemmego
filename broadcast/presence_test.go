package broadcast

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// presenceAuthorizer admits whoever the X-User header names, as that member.
type presenceAuthorizer struct{}

func (presenceAuthorizer) Authorize(context.Context, *http.Request, Channel) error { return nil }

func (presenceAuthorizer) AuthorizePresence(_ context.Context, r *http.Request, _ Channel) (Member, error) {
	user := r.Header.Get("X-User")
	if user == "" {
		return Member{}, ErrUnauthenticated
	}
	return Member{ID: user, Info: map[string]string{"name": "user " + user}}, nil
}

func userRequest(user string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/broadcast/sse", nil)
	r.Header.Set("X-User", user)
	return r
}

// presenceFrames returns the presence frames a connection has received, as
// "here:1,2", "join:2", "leave:1".
func presenceFrames(c *fakeConn) []string {
	frames, _ := c.snapshot()
	var out []string
	for _, f := range frames {
		if f.Kind != FramePresence {
			continue
		}
		var meta struct {
			Action  string
			Member  *Member
			Members []Member
		}
		if err := json.Unmarshal(f.Meta, &meta); err != nil {
			out = append(out, "bad:"+err.Error())
			continue
		}
		switch meta.Action {
		case PresenceHere:
			ids := make([]string, 0, len(meta.Members))
			for _, m := range meta.Members {
				ids = append(ids, m.ID)
			}
			out = append(out, "here:"+strings.Join(ids, ","))
		default:
			out = append(out, meta.Action+":"+meta.Member.ID)
		}
	}
	return out
}

func waitForPresence(t *testing.T, c *fakeConn, want ...string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Join(presenceFrames(c), " ") == strings.Join(want, " ") {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("presence frames %q, want %q", presenceFrames(c), want)
}

// connect admits and serves one connection for user on ch, returning it and
// a function that disconnects it and waits for the hub to let it go.
func connect(t *testing.T, hub *Hub, user string, ch Channel) (*fakeConn, func()) {
	t.Helper()
	r := userRequest(user)
	admission, err := hub.Admit(context.Background(), r, []Channel{ch})
	if err != nil {
		t.Fatalf("admitting %s: %v", user, err)
	}
	if admission.Members[ch].ID != user {
		t.Fatalf("admitted %s as %+v", user, admission.Members[ch])
	}
	conn := newFakeConn()
	served := make(chan struct{})
	go func() {
		defer close(served)
		hub.ServeAdmission(context.Background(), conn, r, admission)
	}()
	return conn, func() {
		conn.Close(CloseReason{Code: CloseClient})
		<-served
	}
}

// Two people, one of them in two tabs: the first connection of each joins,
// everybody already there hears it, each new connection is told who is here,
// and a member leaves with their last connection, not their first. When
// everybody has gone the channel is empty.
func TestPresenceJoinsWithTheFirstConnectionAndLeavesWithTheLast(t *testing.T) {
	hub := New(Config{Authorizer: presenceAuthorizer{}})
	defer hub.Close()
	room := Presence("room", "1")

	ada, adaGone := connect(t, hub, "ada", room)
	waitForPresence(t, ada, "here:ada")

	bob, bobGone := connect(t, hub, "bob", room)
	waitForPresence(t, bob, "here:ada,bob")
	waitForPresence(t, ada, "here:ada", "join:bob")

	adaTab, adaTabGone := connect(t, hub, "ada", room)
	waitForPresence(t, adaTab, "here:ada,bob")

	adaGone()
	time.Sleep(50 * time.Millisecond) // a leave would have arrived by now
	waitForPresence(t, bob, "here:ada,bob")

	adaTabGone()
	waitForPresence(t, bob, "here:ada,bob", "leave:ada")
	if frames, _ := adaTab.snapshot(); len(frames) == 0 {
		t.Fatal("the second tab saw nothing")
	}

	bobGone()
	members, err := hub.Presence().Members(context.Background(), room)
	if err != nil || len(members) != 0 {
		t.Fatalf("members after everybody left: %v (%v)", members, err)
	}
}

// A subscriber the authorizer does not admit gets no presence, and an
// authorizer that knows nothing of presence admits nobody.
func TestPresenceIsRefusedWithoutAPresenceAuthorizer(t *testing.T) {
	hub := New(Config{Authorizer: permit()})
	defer hub.Close()
	if _, err := hub.Admit(context.Background(), userRequest("ada"), []Channel{Presence("room", "1")}); err == nil {
		t.Fatal("a presence channel was admitted by an authorizer without AuthorizePresence")
	}
	hub = New(Config{Authorizer: presenceAuthorizer{}})
	defer hub.Close()
	if _, err := hub.Admit(context.Background(), userRequest(""), []Channel{Presence("room", "1")}); err != ErrUnauthenticated {
		t.Fatalf("an anonymous subscriber: %v, want ErrUnauthenticated", err)
	}
}

// A WebSocket client adding a presence channel mid-connection joins it, and
// unsubscribing leaves it.
func TestPresenceChannelsAddedAndRemovedMidConnection(t *testing.T) {
	hub := New(Config{Authorizer: presenceAuthorizer{}})
	defer hub.Close()
	room := Presence("room", "2")
	watcher, gone := connect(t, hub, "bob", room)
	defer gone()
	waitForPresence(t, watcher, "here:bob")

	r := userRequest("ada")
	conn := newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go hub.Serve(ctx, conn, r, []Channel{"private-user.ada"}, nil)
	conn.waitForFrames(t, 1)

	conn.commands <- Command{Kind: CommandSubscribe, Channels: []Channel{room}}
	waitForPresence(t, conn, "here:ada,bob")
	waitForPresence(t, watcher, "here:bob", "join:ada")

	conn.commands <- Command{Kind: CommandUnsubscribe, Channels: []Channel{room}}
	waitForPresence(t, watcher, "here:bob", "join:ada", "leave:ada")
}

// gatedPresence is an in-process store that expires, so the hub renews its
// connections, and that holds one renewal of ada's back until her leave has
// reached it or a while has passed.
type gatedPresence struct {
	memoryPresence
	armed   atomic.Bool
	entered chan struct{}
	leaving chan struct{}
	left    sync.Once
}

func (g *gatedPresence) PresenceTTL() time.Duration { return 300 * time.Millisecond }

func (g *gatedPresence) Join(ctx context.Context, ch Channel, conn string, m Member) (PresenceChange, error) {
	if m.ID == "ada" && g.armed.CompareAndSwap(true, false) {
		close(g.entered)
		select {
		case <-g.leaving:
		case <-time.After(200 * time.Millisecond):
		}
	}
	return g.memoryPresence.Join(ctx, ch, conn, m)
}

func (g *gatedPresence) Leave(ctx context.Context, ch Channel, conn string) (PresenceChange, error) {
	g.left.Do(func() { close(g.leaving) })
	return g.memoryPresence.Leave(ctx, ch, conn)
}

// A connection that leaves while the hub is renewing it stays gone. The
// renewal had read the connection's channels already, and a renewal is a
// join: reaching the store after the leave, it recorded the connection
// again — announced as joining, and left on no connection to say goodbye.
func TestALeaveDuringARenewalIsNotUndoneByIt(t *testing.T) {
	store := &gatedPresence{entered: make(chan struct{}), leaving: make(chan struct{})}
	hub := New(Config{Authorizer: presenceAuthorizer{}, Presence: store})
	defer hub.Close()
	room := Presence("room", "1")

	ada, adaGone := connect(t, hub, "ada", room)
	waitForPresence(t, ada, "here:ada")
	bob, bobGone := connect(t, hub, "bob", room)
	defer bobGone()
	waitForPresence(t, bob, "here:ada,bob")

	store.armed.Store(true)
	select {
	case <-store.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the hub never renewed ada's connection")
	}
	adaGone()

	waitForPresence(t, bob, "here:ada,bob", "leave:ada")
	members, err := store.Members(context.Background(), room)
	if err != nil || len(members) != 1 || members[0].ID != "bob" {
		t.Fatalf("members after ada left mid-renewal: %v (%v)", members, err)
	}
}
