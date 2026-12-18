package oauth2

import (
	"context"
	"time"
)

// PruneDynamicClients satisfies ClientPruner.
func (m *MemoryStore) PruneDynamicClients(_ context.Context, createdBefore time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	used := map[string]bool{}
	for _, code := range m.authCodes {
		used[code.ClientID] = true
	}
	for _, token := range m.access {
		used[token.ClientID] = true
	}
	for _, token := range m.refresh {
		used[token.ClientID] = true
	}
	for _, device := range m.devices {
		used[device.ClientID] = true
	}

	var removed int64
	for id, client := range m.clients {
		if client.Dynamic && client.CreatedAt.Before(createdBefore) && !used[id] {
			delete(m.clients, id)
			removed++
		}
	}
	return removed, nil
}

// CreateRefreshToken satisfies RefreshWriter.
func (m *MemoryStore) CreateRefreshToken(_ Context, token *RefreshToken) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.refresh[token.ID]; exists {
		return ErrDuplicate
	}
	m.refresh[token.ID] = cloneRefresh(token)
	return nil
}

// TouchAccessToken satisfies AccessTokenToucher.
func (m *MemoryStore) TouchAccessToken(_ context.Context, jti string, now, staleBefore time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	token, ok := m.access[jti]
	if !ok {
		return nil
	}
	if token.LastUsedAt == nil || token.LastUsedAt.Before(staleBefore) {
		used := now.UTC()
		token.LastUsedAt = &used
	}
	return nil
}
