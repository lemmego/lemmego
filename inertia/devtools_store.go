package inertia

import (
	"encoding/json"
	"slices"
	"sync"
	"time"
)

// devToolsStore keeps recorded entries in memory.
//
// In memory rather than on disk because a Lemmego application is one
// process: the extension fetches an entry moments after the response that
// named it, from the process that recorded it. A restart loses the history,
// which is what restarting a development server is for. A recorder behind
// PHP-FPM has to write files, because many processes answer and share
// nothing else.
//
// Each browser tab keeps its own Limit newest entries, so a busy tab cannot
// evict another's history, and nothing is kept longer than TTL. Entries a
// browser sent without a tab header — a request before the extension knew the
// host — share one more bucket of the same size.
type devToolsStore struct {
	mu      sync.Mutex
	limit   int
	ttl     time.Duration
	entries map[string]storedEntry
	byTab   map[string][]string // ids, oldest first
}

type storedEntry struct {
	recorded time.Time
	tab      string
	body     []byte // the entry, as served
	summary  devToolsMeta
}

func newDevToolsStore(limit int, ttl time.Duration) *devToolsStore {
	return &devToolsStore{limit: limit, ttl: ttl, entries: map[string]storedEntry{}, byTab: map[string][]string{}}
}

// save stores an entry. It is serialised here, once, so the copy served later
// cannot change after the request that produced it has moved on.
func (s *devToolsStore) save(entry devToolsEntry, now time.Time) error {
	body, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	tab := ""
	if entry.Meta.TabUUID != nil {
		tab = *entry.Meta.TabUUID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneExpired(now)
	s.entries[entry.Meta.ID] = storedEntry{recorded: now, tab: tab, body: body, summary: entry.Meta}
	ids := append(s.byTab[tab], entry.Meta.ID)
	for len(ids) > s.limit {
		delete(s.entries, ids[0])
		ids = ids[1:]
	}
	s.byTab[tab] = ids
	return nil
}

func (s *devToolsStore) get(id string, now time.Time) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[id]
	if !ok || now.Sub(entry.recorded) > s.ttl {
		return nil, false
	}
	return entry.body, true
}

type devToolsFilter struct {
	component     string
	include       []string
	exclude       []string
	offset, limit int
}

// summaries is every live entry's __meta, newest first, filtered.
func (s *devToolsStore) summaries(filter devToolsFilter, now time.Time) []devToolsMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneExpired(now)
	list := make([]devToolsMeta, 0, len(s.entries))
	for _, entry := range s.entries {
		meta := entry.summary
		if filter.component != "" && (meta.Component == nil || *meta.Component != filter.component) {
			continue
		}
		if len(filter.include) > 0 && !slices.Contains(filter.include, meta.RequestType) {
			continue
		}
		if slices.Contains(filter.exclude, meta.RequestType) {
			continue
		}
		list = append(list, meta)
	}
	slices.SortFunc(list, func(a, b devToolsMeta) int {
		switch {
		case a.Utime > b.Utime:
			return -1
		case a.Utime < b.Utime:
			return 1
		}
		return 0
	})
	if filter.offset >= len(list) {
		return []devToolsMeta{}
	}
	list = list[filter.offset:]
	if filter.limit > 0 && filter.limit < len(list) {
		list = list[:filter.limit]
	}
	return list
}

func (s *devToolsStore) pruneExpired(now time.Time) {
	for tab, ids := range s.byTab {
		kept := ids[:0]
		for _, id := range ids {
			if entry, ok := s.entries[id]; ok && now.Sub(entry.recorded) <= s.ttl {
				kept = append(kept, id)
			} else {
				delete(s.entries, id)
			}
		}
		if len(kept) == 0 {
			delete(s.byTab, tab)
		} else {
			s.byTab[tab] = kept
		}
	}
}
