package broadcast

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// PresencePrefix marks a presence channel: a private channel that also
// knows who is on it.
const PresencePrefix = "presence-"

// Presence assembles a presence channel from parts, joined with ".".
//
//	broadcast.Presence("room", "42")  // presence-room.42
func Presence(parts ...string) Channel {
	return Channel(PresencePrefix + strings.Join(parts, "."))
}

// IsPresence reports whether this is a presence channel. A presence channel
// is authorized as a private one is, by a PresenceAuthorizer that also says
// who the subscriber is.
func (c Channel) IsPresence() bool {
	return strings.HasPrefix(string(c), PresencePrefix)
}

// authorized reports whether subscribing needs the authorizer.
func (c Channel) authorized() bool { return c.IsPrivate() || c.IsPresence() }

// Member is somebody on a presence channel, as every subscriber sees them.
//
// ID identifies the person, not the connection: two tabs, or a phone and a
// laptop, are one member, who joins with the first connection and leaves
// with the last. Info is what the others are shown — a name, an avatar —
// and travels to every subscriber, so it holds nothing private. It is
// encoded as JSON when the member joins.
type Member struct {
	ID   string `json:"id"`
	Info any    `json:"info,omitempty"`
}

// PresenceAuthorizer is the optional capability of an Authorizer that admits
// subscribers to presence channels: it decides as Authorize does — nil,
// ErrUnauthenticated, ErrForbidden, or any other error for a failure to
// decide — and on success says who the subscriber is. The broadcast
// provider's Presence rules implement it.
type PresenceAuthorizer interface {
	AuthorizePresence(ctx context.Context, r *http.Request, ch Channel) (Member, error)
}

// PresenceStore keeps who is on each presence channel, for every process
// that shares it. The in-process bus is one, for a single process; the redis
// bus is one, for several. A bus that is not one leaves presence channels
// refused unless Config.Presence names a store.
type PresenceStore interface {
	// Join records connection conn of member m on ch. Joining a
	// connection already recorded renews it. Joined holds m when this is
	// its first connection on ch; Left holds any member whose every
	// connection had expired (a store that expires them), for the caller to
	// announce.
	Join(ctx context.Context, ch Channel, conn string, m Member) (PresenceChange, error)

	// Leave forgets connection conn on ch. Left holds its member when this
	// was the member's last connection.
	Leave(ctx context.Context, ch Channel, conn string) (PresenceChange, error)

	// Members returns everybody on ch, ordered by ID.
	Members(ctx context.Context, ch Channel) ([]Member, error)
}

// PresenceExpiry is the optional capability of a PresenceStore whose
// connections expire unless renewed — which is what removes the members of
// a process that stopped without saying goodbye. The hub renews its own
// connections three times per TTL, by joining them again.
type PresenceExpiry interface {
	PresenceTTL() time.Duration
}

// PresenceChange is who joined and who left as the result of one store
// call.
type PresenceChange struct {
	Joined []Member
	Left   []Member
}

// Presence actions, as a FramePresence's meta carries them.
const (
	PresenceHere  = "here"
	PresenceJoin  = "join"
	PresenceLeave = "leave"
)

// PresenceMeta is the body of a FramePresence: "here" with every member,
// sent to a connection when it subscribes; "join" and "leave" with one,
// sent to every subscriber as members come and go.
type PresenceMeta struct {
	Action  string   `json:"action"`
	Member  *Member  `json:"member,omitempty"`
	Members []Member `json:"members,omitempty"`
}

// presenceEventName is the name a join or leave crosses the bus under. The
// hub turns it into a FramePresence before any client sees it, and refuses
// it from an application's publish.
const presenceEventName = reservedEventPrefix + "presence"

// ErrNoPresence reports a presence channel on a hub with nowhere to keep
// its members: a bus that is not a PresenceStore, and no Config.Presence.
var ErrNoPresence = errors.New("broadcast: presence channels need a presence store; " +
	"the in-process and redis buses are both one — a bus of your own needs Config.Presence")

// SortMembers orders members by ID, as Members returns them.
func SortMembers(members []Member) {
	slices.SortFunc(members, func(a, b Member) int { return strings.Compare(a.ID, b.ID) })
}

// Presence returns the store this hub keeps presence channels' members in,
// or nil when it has none — for code that wants to know who is on a channel
// without subscribing to it:
//
//	members, err := hub.Presence().Members(ctx, broadcast.Presence("room", id))
func (h *Hub) Presence() PresenceStore { return h.presence }

// presenceStore is the store the hub keeps members in, or nil.
func (c Config) presenceStore() PresenceStore {
	if c.Presence != nil {
		return c.Presence
	}
	if store, ok := c.Bus.(PresenceStore); ok {
		return store
	}
	return nil
}

// authorizePresence asks the authorizer who the subscriber to ch is.
func (h *Hub) authorizePresence(ctx context.Context, r *http.Request, ch Channel) (Member, error) {
	if h.presence == nil {
		return Member{}, ErrNoPresence
	}
	authorizer, ok := h.cfg.Authorizer.(PresenceAuthorizer)
	if !ok {
		// Refused as "not yours": an authorizer that has never heard of
		// presence has admitted nobody.
		return Member{}, ErrForbidden
	}
	member, err := authorizer.AuthorizePresence(ctx, r, ch)
	if err != nil {
		return Member{}, err
	}
	if member.ID == "" {
		return Member{}, fmt.Errorf("broadcast: the authorizer admitted %s without saying who the member is (Member.ID is empty)", ch)
	}
	// Encoded once, here, so a member whose info cannot be marshalled is
	// refused at subscribe and every store sees the same bytes.
	if member.Info != nil {
		if _, isRaw := member.Info.(json.RawMessage); !isRaw {
			raw, err := json.Marshal(member.Info)
			if err != nil {
				return Member{}, fmt.Errorf("broadcast: encoding the member info for %s: %w", ch, err)
			}
			member.Info = json.RawMessage(raw)
		}
	}
	return member, nil
}

// join puts a connection on a presence channel: it records the member,
// announces a first connection to every subscriber, and sends this
// connection everybody who is here. Called from the connection's own
// goroutine, after the channel's subscription is live, so a join or leave
// racing the snapshot reaches the connection as a frame after "here" — and
// the client, which keys members by ID, ignores a join of somebody it has
// and a leave of somebody it has not.
func (h *Hub) join(ctx context.Context, state *connState, ch Channel, m Member) error {
	change, err := h.presence.Join(ctx, ch, state.stream, m)
	if err != nil {
		return err
	}
	state.joined(ch, m)
	h.startRenewing()
	h.announce(ctx, ch, change)
	members, err := h.presence.Members(ctx, ch)
	if err != nil {
		return err
	}
	return h.sendPresence(ctx, state, ch, PresenceMeta{Action: PresenceHere, Members: members})
}

// leave takes a connection off a presence channel and announces the
// member's last connection going.
func (h *Hub) leave(state *connState, ch Channel) {
	state.storeMu.Lock()
	defer state.storeMu.Unlock()
	if !state.left(ch) {
		return
	}
	// Not the request's context, which is done by the time a connection is
	// cleaned up: the leave has to reach the store and the other
	// subscribers anyway.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	change, err := h.presence.Leave(ctx, ch, state.stream)
	if err != nil {
		h.cfg.Logger.Warn("broadcast: a presence leave was not recorded; the store expires it",
			"channel", ch, "stream", state.stream, "error", err)
		return
	}
	h.announce(ctx, ch, change)
}

// announce publishes joins and leaves to every subscriber of ch, in every
// process.
func (h *Hub) announce(ctx context.Context, ch Channel, change PresenceChange) {
	send := func(action string, m Member) {
		data, err := json.Marshal(PresenceMeta{Action: action, Member: &m})
		if err != nil {
			return
		}
		event := Event{Name: presenceEventName, Data: data, ID: newEventID(), At: time.Now().UTC()}
		if err := h.cfg.Bus.Publish(ctx, ch, event); err != nil {
			h.publishErrors.Add(1)
			h.cfg.Logger.Warn("broadcast: a presence change was not published",
				"channel", ch, "action", action, "member", m.ID, "error", err)
		}
	}
	for _, m := range change.Left {
		send(PresenceLeave, m)
	}
	for _, m := range change.Joined {
		send(PresenceJoin, m)
	}
}

func (h *Hub) sendPresence(ctx context.Context, state *connState, ch Channel, meta PresenceMeta) error {
	body, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return h.write(ctx, state, Frame{Kind: FramePresence, Channel: ch, Meta: body})
}

// startRenewing starts, once, the loop that renews this process's presence
// connections in a store that expires them.
func (h *Hub) startRenewing() {
	expiry, ok := h.presence.(PresenceExpiry)
	if !ok || expiry.PresenceTTL() <= 0 {
		return
	}
	h.renewOnce.Do(func() {
		interval := expiry.PresenceTTL() / 3
		go h.renew(interval)
	})
}

// renew re-joins every presence connection this process holds, every
// interval, until the hub closes — which keeps them from expiring, and
// sweeps the members of a process that stopped renewing its own, announcing
// that they left.
func (h *Hub) renew(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-h.stopRenewing:
			return
		case <-ticker.C:
		}
		h.mu.RLock()
		states := make([]*connState, 0, len(h.conns))
		for state := range h.conns {
			states = append(states, state)
		}
		h.mu.RUnlock()
		for _, state := range states {
			for ch := range state.presenceSnapshot() {
				h.renewOne(state, ch, interval)
			}
		}
	}
}

// renewOne renews one connection on one channel, unless it has left since
// the loop read its channels. See connState.storeMu.
func (h *Hub) renewOne(state *connState, ch Channel, timeout time.Duration) {
	state.storeMu.Lock()
	defer state.storeMu.Unlock()
	m, ok := state.memberOn(ch)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	change, err := h.presence.Join(ctx, ch, state.stream, m)
	if err != nil {
		h.cfg.Logger.Warn("broadcast: a presence connection was not renewed",
			"channel", ch, "stream", state.stream, "error", err)
		return
	}
	h.announce(ctx, ch, change)
}

// memoryPresence is the in-process bus's presence store: members are
// counted by connection, and nothing expires, because in one process a
// connection that ends always says so.
type memoryPresence struct {
	mu       sync.Mutex
	channels map[Channel]*presenceChannel
}

type presenceChannel struct {
	conns   map[string]string // connection → member ID
	count   map[string]int    // member ID → connections
	members map[string]Member // member ID → member
}

func (p *memoryPresence) Join(_ context.Context, ch Channel, conn string, m Member) (PresenceChange, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.channels == nil {
		p.channels = map[Channel]*presenceChannel{}
	}
	pc := p.channels[ch]
	if pc == nil {
		pc = &presenceChannel{conns: map[string]string{}, count: map[string]int{}, members: map[string]Member{}}
		p.channels[ch] = pc
	}
	pc.members[m.ID] = m
	if _, ok := pc.conns[conn]; ok {
		return PresenceChange{}, nil
	}
	pc.conns[conn] = m.ID
	pc.count[m.ID]++
	if pc.count[m.ID] == 1 {
		return PresenceChange{Joined: []Member{m}}, nil
	}
	return PresenceChange{}, nil
}

func (p *memoryPresence) Leave(_ context.Context, ch Channel, conn string) (PresenceChange, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pc := p.channels[ch]
	if pc == nil {
		return PresenceChange{}, nil
	}
	id, ok := pc.conns[conn]
	if !ok {
		return PresenceChange{}, nil
	}
	delete(pc.conns, conn)
	pc.count[id]--
	if pc.count[id] > 0 {
		return PresenceChange{}, nil
	}
	m := pc.members[id]
	delete(pc.count, id)
	delete(pc.members, id)
	if len(pc.conns) == 0 {
		delete(p.channels, ch)
	}
	return PresenceChange{Left: []Member{m}}, nil
}

func (p *memoryPresence) Members(_ context.Context, ch Channel) ([]Member, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pc := p.channels[ch]
	if pc == nil {
		return []Member{}, nil
	}
	out := make([]Member, 0, len(pc.members))
	for _, m := range pc.members {
		out = append(out, m)
	}
	SortMembers(out)
	return out, nil
}
