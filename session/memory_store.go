package session

import (
	"sync"
	"time"

	"lemmego.org/clock"
)

// MemoryStore keeps sessions in the process, for development and tests. It
// stands in for scs's memstore, whose StopCleanup reads a channel its cleanup
// goroutine assigns, unsynchronised: stopping one soon after creating it is a
// data race, and can leave the goroutine running.
type MemoryStore struct {
	mu    sync.RWMutex
	items map[string]memoryItem
	stop  chan struct{}
	once  sync.Once
	clock storeClock
}

type memoryItem struct {
	data   []byte
	expiry time.Time
}

// NewMemoryStore returns a store that removes expired sessions every
// cleanupInterval, until StopCleanup. Zero or less removes them only as they
// are read.
func NewMemoryStore(cleanupInterval time.Duration) *MemoryStore {
	m := &MemoryStore{items: make(map[string]memoryItem), stop: make(chan struct{})}
	if cleanupInterval > 0 {
		go m.cleanup(cleanupInterval)
	}
	return m
}

// SetClock judges expiry by c rather than the system clock. The session
// provider sets the application's, so a test that travels past a session's
// lifetime finds it gone.
func (m *MemoryStore) SetClock(c *clock.Clock) { m.clock.set(c) }

func (m *MemoryStore) Find(token string) ([]byte, bool, error) {
	m.mu.RLock()
	item, ok := m.items[token]
	m.mu.RUnlock()
	if !ok || !m.clock.now().Before(item.expiry) {
		return nil, false, nil
	}
	return item.data, true, nil
}

func (m *MemoryStore) Commit(token string, b []byte, expiry time.Time) error {
	m.mu.Lock()
	m.items[token] = memoryItem{data: b, expiry: m.clock.expiry(expiry)}
	m.mu.Unlock()
	return nil
}

func (m *MemoryStore) Delete(token string) error {
	m.mu.Lock()
	delete(m.items, token)
	m.mu.Unlock()
	return nil
}

// All returns every session that has not expired, keyed by token.
func (m *MemoryStore) All() (map[string][]byte, error) {
	now := m.clock.now()
	m.mu.RLock()
	defer m.mu.RUnlock()
	all := make(map[string][]byte, len(m.items))
	for token, item := range m.items {
		if now.Before(item.expiry) {
			all[token] = item.data
		}
	}
	return all, nil
}

// StopCleanup ends the cleanup goroutine. It is safe to call at any time,
// and more than once.
func (m *MemoryStore) StopCleanup() {
	m.once.Do(func() { close(m.stop) })
}

func (m *MemoryStore) cleanup(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			m.deleteExpired()
		case <-m.stop:
			return
		}
	}
}

func (m *MemoryStore) deleteExpired() {
	now := m.clock.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for token, item := range m.items {
		if !now.Before(item.expiry) {
			delete(m.items, token)
		}
	}
}
