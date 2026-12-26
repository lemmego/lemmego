package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	goredis "github.com/go-redis/redis/v8"

	"lemmego.org/broadcast"
)

// DefaultPresenceTTL is how long a presence connection outlives its last
// renewal. The hub renews three times per TTL, so a process that stops
// without a goodbye — a crash, a kill -9, a lost network — has its members
// swept, and their leaving announced, within about a TTL and a third.
const DefaultPresenceTTL = 60 * time.Second

var _ broadcast.PresenceStore = (*Bus)(nil)
var _ broadcast.PresenceExpiry = (*Bus)(nil)

// Presence state lives in four keys per channel, sharing one hash tag so a
// Redis Cluster keeps them on one slot and a script can touch all four:
//
//	<prefix>:pr:{<channel>}:conns  hash  connection → member id
//	<prefix>:pr:{<channel>}:exp    zset  connection → expiry (ms, Redis's clock)
//	<prefix>:pr:{<channel>}:count  hash  member id → live connections
//	<prefix>:pr:{<channel>}:info   hash  member id → member JSON
//
// Every change is one script, so two processes joining or leaving at once
// cannot both announce a member: the count is decremented and tested inside
// Redis. Expiry is measured on Redis's clock (TIME), not each process's, so
// clock skew between replicas cannot expire a live connection.
func (b *Bus) presenceKeys(channel broadcast.Channel) []string {
	base := b.prefix + ":pr:{" + string(channel) + "}:"
	return []string{base + "conns", base + "exp", base + "count", base + "info"}
}

// joinScript sweeps expired connections, announcing members left with none,
// then records (or renews) one connection.
//
// ARGV: connection, member id, member JSON, TTL in ms.
var joinScript = goredis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local ttl = tonumber(ARGV[4])
local left = {}
for _, c in ipairs(redis.call('ZRANGEBYSCORE', KEYS[2], '-inf', now)) do
  if c ~= ARGV[1] then
    local mid = redis.call('HGET', KEYS[1], c)
    redis.call('HDEL', KEYS[1], c)
    redis.call('ZREM', KEYS[2], c)
    if mid then
      if redis.call('HINCRBY', KEYS[3], mid, -1) <= 0 then
        local m = redis.call('HGET', KEYS[4], mid)
        redis.call('HDEL', KEYS[3], mid)
        redis.call('HDEL', KEYS[4], mid)
        if m then table.insert(left, m) end
      end
    end
  end
end
local joined = 0
if not redis.call('HGET', KEYS[1], ARGV[1]) then
  redis.call('HSET', KEYS[1], ARGV[1], ARGV[2])
  if redis.call('HINCRBY', KEYS[3], ARGV[2], 1) == 1 then joined = 1 end
end
redis.call('HSET', KEYS[4], ARGV[2], ARGV[3])
redis.call('ZADD', KEYS[2], now + ttl, ARGV[1])
local keep = math.ceil(ttl / 1000) * 2
for i = 1, 4 do redis.call('EXPIRE', KEYS[i], keep) end
return {joined, left}
`)

// leaveScript forgets one connection, returning its member when it was the
// last.
//
// ARGV: connection.
var leaveScript = goredis.NewScript(`
local mid = redis.call('HGET', KEYS[1], ARGV[1])
if not mid then return false end
redis.call('HDEL', KEYS[1], ARGV[1])
redis.call('ZREM', KEYS[2], ARGV[1])
if redis.call('HINCRBY', KEYS[3], mid, -1) <= 0 then
  local m = redis.call('HGET', KEYS[4], mid)
  redis.call('HDEL', KEYS[3], mid)
  redis.call('HDEL', KEYS[4], mid)
  return m
end
return false
`)

// membersScript lists the members with a live connection. It changes
// nothing: a sweep belongs to a join, which announces what it sweeps.
var membersScript = goredis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local seen, out = {}, {}
for _, c in ipairs(redis.call('ZRANGEBYSCORE', KEYS[2], '(' .. now, '+inf')) do
  local mid = redis.call('HGET', KEYS[1], c)
  if mid and not seen[mid] then
    seen[mid] = true
    local m = redis.call('HGET', KEYS[4], mid)
    if m then table.insert(out, m) end
  end
end
return out
`)

// PresenceTTL is how long a connection outlives its last renewal.
func (b *Bus) PresenceTTL() time.Duration { return b.presenceTTL }

// Join records a connection on a presence channel, renewing it when it is
// already recorded, and sweeps the connections whose process stopped
// renewing them.
func (b *Bus) Join(ctx context.Context, channel broadcast.Channel, conn string, m broadcast.Member) (broadcast.PresenceChange, error) {
	if b.isClosed() {
		return broadcast.PresenceChange{}, broadcast.ErrClosed
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		return broadcast.PresenceChange{}, fmt.Errorf("broadcast/redis: encoding a member: %w", err)
	}
	reply, err := joinScript.Run(ctx, b.client, b.presenceKeys(channel),
		conn, m.ID, encoded, strconv.FormatInt(b.presenceTTL.Milliseconds(), 10)).Result()
	if err != nil {
		return broadcast.PresenceChange{}, fmt.Errorf("%w: joining %s: %w", broadcast.ErrBusUnavailable, channel, err)
	}
	parts, ok := reply.([]any)
	if !ok || len(parts) != 2 {
		return broadcast.PresenceChange{}, fmt.Errorf("broadcast/redis: an unexpected reply to a join: %v", reply)
	}
	var change broadcast.PresenceChange
	if joined, _ := parts[0].(int64); joined == 1 {
		change.Joined = []broadcast.Member{m}
	}
	change.Left = decodeMembers(parts[1])
	return change, nil
}

// Leave forgets a connection on a presence channel.
//
// A closed bus refuses, without touching Redis, because it can no longer
// publish: a leave recorded now would take the member out of the store with
// nobody told, and no sweep could find it afterwards. Refused, the
// connection stays in the store until its TTL runs out, and the next process
// to renew sweeps it and announces the leave. Close sets this off itself:
// it ends every subscription, and the hub closes the connections they
// belonged to. With a client the bus does not own, every one of those leaves
// was recorded and none announced; with its own, they raced the client
// closing, and one that reached Redis first was recorded with its reply
// lost.
func (b *Bus) Leave(ctx context.Context, channel broadcast.Channel, conn string) (broadcast.PresenceChange, error) {
	if b.isClosed() {
		return broadcast.PresenceChange{}, broadcast.ErrClosed
	}
	reply, err := leaveScript.Run(ctx, b.client, b.presenceKeys(channel), conn).Result()
	if err == goredis.Nil {
		return broadcast.PresenceChange{}, nil
	}
	if err != nil {
		return broadcast.PresenceChange{}, fmt.Errorf("%w: leaving %s: %w", broadcast.ErrBusUnavailable, channel, err)
	}
	return broadcast.PresenceChange{Left: decodeMembers([]any{reply})}, nil
}

// Members returns everybody with a live connection on a presence channel,
// ordered by ID.
func (b *Bus) Members(ctx context.Context, channel broadcast.Channel) ([]broadcast.Member, error) {
	if b.isClosed() {
		return nil, broadcast.ErrClosed
	}
	reply, err := membersScript.Run(ctx, b.client, b.presenceKeys(channel)).Result()
	if err != nil && err != goredis.Nil {
		return nil, fmt.Errorf("%w: listing %s: %w", broadcast.ErrBusUnavailable, channel, err)
	}
	members := decodeMembers(reply)
	if members == nil {
		members = []broadcast.Member{}
	}
	broadcast.SortMembers(members)
	return members, nil
}

func decodeMembers(reply any) []broadcast.Member {
	items, _ := reply.([]any)
	var out []broadcast.Member
	for _, item := range items {
		raw, ok := item.(string)
		if !ok {
			continue
		}
		var wire struct {
			ID   string          `json:"id"`
			Info json.RawMessage `json:"info"`
		}
		if json.Unmarshal([]byte(raw), &wire) != nil || wire.ID == "" {
			continue
		}
		m := broadcast.Member{ID: wire.ID}
		if len(wire.Info) > 0 {
			m.Info = wire.Info
		}
		out = append(out, m)
	}
	return out
}
