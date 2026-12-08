package ai

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	ErrConversationScope    = errors.New("ai: conversation scope is required")
	ErrConversationNotFound = errors.New("ai: conversation not found")
	ErrConversationExists   = errors.New("ai: conversation already exists")
)

// ConversationScope binds a conversation to one tenant and participant. Build
// it from authenticated server context; never accept it from prompt text or a
// model tool argument.
type ConversationScope struct {
	TenantID        string `json:"tenant_id"`
	ParticipantType string `json:"participant_type"`
	ParticipantID   string `json:"participant_id"`
}

// Conversation stores one agent's message history for a scoped participant.
type Conversation struct {
	ID        string            `json:"id"`
	Agent     string            `json:"agent"`
	Scope     ConversationScope `json:"scope"`
	Messages  []Message         `json:"messages"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// ConversationStore persists conversation history. Durable implementations
// must scope every read, append, and delete by all three scope fields.
type ConversationStore interface {
	Create(context.Context, Conversation) error
	Load(context.Context, ConversationScope, string) (Conversation, error)
	Append(context.Context, ConversationScope, string, []Message) error
	Delete(context.Context, ConversationScope, string) error
}

// MemoryConversationStore is an isolated in-memory implementation for tests
// and single-process development. Use a durable store in multi-process apps.
type MemoryConversationStore struct {
	mu   sync.RWMutex
	rows map[string]Conversation
}

// NewMemoryConversationStore creates an empty in-memory store.
func NewMemoryConversationStore() *MemoryConversationStore {
	return &MemoryConversationStore{rows: make(map[string]Conversation)}
}

// Create inserts a conversation, cloning message data so callers cannot mutate
// the stored history through shared slices.
func (s *MemoryConversationStore) Create(ctx context.Context, conversation Conversation) error {
	if err := checkConversationContext(ctx); err != nil {
		return err
	}
	if s == nil || !validConversationScope(conversation.Scope) {
		return ErrConversationScope
	}
	if strings.TrimSpace(conversation.ID) == "" || strings.TrimSpace(conversation.Agent) == "" {
		return fmt.Errorf("%w: conversation id and agent are required", ErrInvalidInput)
	}
	if conversation.CreatedAt.IsZero() {
		conversation.CreatedAt = time.Now().UTC()
	} else {
		conversation.CreatedAt = conversation.CreatedAt.UTC()
	}
	if conversation.UpdatedAt.IsZero() || conversation.UpdatedAt.Before(conversation.CreatedAt) {
		conversation.UpdatedAt = conversation.CreatedAt
	} else {
		conversation.UpdatedAt = conversation.UpdatedAt.UTC()
	}
	key := conversationKey(conversation.Scope, conversation.ID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.rows[key]; exists {
		return fmt.Errorf("%w: %q", ErrConversationExists, conversation.ID)
	}
	s.rows[key] = cloneConversation(conversation)
	return nil
}

// Load returns a deep copy. An unrecognized scope returns the same error as an
// unknown ID, so the caller cannot test whether another participant's record
// exists.
func (s *MemoryConversationStore) Load(ctx context.Context, scope ConversationScope, id string) (Conversation, error) {
	if err := checkConversationContext(ctx); err != nil {
		return Conversation{}, err
	}
	if s == nil || !validConversationScope(scope) || strings.TrimSpace(id) == "" {
		return Conversation{}, ErrConversationScope
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	conversation, ok := s.rows[conversationKey(scope, id)]
	if !ok {
		return Conversation{}, ErrConversationNotFound
	}
	return cloneConversation(conversation), nil
}

// Append adds messages to one scoped conversation and advances UpdatedAt.
func (s *MemoryConversationStore) Append(ctx context.Context, scope ConversationScope, id string, messages []Message) error {
	if err := checkConversationContext(ctx); err != nil {
		return err
	}
	if s == nil || !validConversationScope(scope) || strings.TrimSpace(id) == "" {
		return ErrConversationScope
	}
	if len(messages) == 0 {
		return fmt.Errorf("%w: at least one conversation message is required", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := conversationKey(scope, id)
	conversation, ok := s.rows[key]
	if !ok {
		return ErrConversationNotFound
	}
	conversation.Messages = append(conversation.Messages, cloneMessages(messages)...)
	now := time.Now().UTC()
	if !now.After(conversation.UpdatedAt) {
		now = conversation.UpdatedAt.Add(time.Nanosecond)
	}
	conversation.UpdatedAt = now
	s.rows[key] = conversation
	return nil
}

// Delete removes a conversation only when the supplied scope matches it.
func (s *MemoryConversationStore) Delete(ctx context.Context, scope ConversationScope, id string) error {
	if err := checkConversationContext(ctx); err != nil {
		return err
	}
	if s == nil || !validConversationScope(scope) || strings.TrimSpace(id) == "" {
		return ErrConversationScope
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := conversationKey(scope, id)
	if _, ok := s.rows[key]; !ok {
		return ErrConversationNotFound
	}
	delete(s.rows, key)
	return nil
}

func checkConversationContext(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("%w: context is required", ErrInvalidInput)
	}
	return ctx.Err()
}

func validConversationScope(scope ConversationScope) bool {
	return strings.TrimSpace(scope.TenantID) != "" && strings.TrimSpace(scope.ParticipantType) != "" && strings.TrimSpace(scope.ParticipantID) != ""
}

func conversationKey(scope ConversationScope, id string) string {
	return fmt.Sprintf("%d:%s%d:%s%d:%s%d:%s", len(scope.TenantID), scope.TenantID,
		len(scope.ParticipantType), scope.ParticipantType, len(scope.ParticipantID), scope.ParticipantID, len(id), id)
}

func cloneConversation(conversation Conversation) Conversation {
	conversation.Messages = cloneMessages(conversation.Messages)
	return conversation
}

func cloneMessages(messages []Message) []Message {
	cloned := make([]Message, len(messages))
	for i, message := range messages {
		cloned[i] = message
		cloned[i].ToolCalls = append([]ToolCall(nil), message.ToolCalls...)
		for j := range cloned[i].ToolCalls {
			cloned[i].ToolCalls[j].Arguments = append([]byte(nil), message.ToolCalls[j].Arguments...)
		}
		cloned[i].ContentParts = append([]ContentPart(nil), message.ContentParts...)
		for j := range cloned[i].ContentParts {
			cloned[i].ContentParts[j].Media.Data = append([]byte(nil), message.ContentParts[j].Media.Data...)
		}
	}
	return cloned
}
