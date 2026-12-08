// Package sqlstore provides the optional SQL-backed conversation store.
package sqlstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"lemmego.org/ai"
	"lemmego.org/db"
	"lemmego.org/migration"
)

const (
	tableName        = "lemmego_ai_conversations"
	migrationVersion = "20261209000100"
	appendRetries    = 5
)

// Store persists conversation records through the application's existing SQL
// connection. It borrows that pool and does not open or close another one.
type Store struct {
	pool    *sql.DB
	dialect string
}

// New creates a store that uses the configured application's SQL connection.
func New(connection db.Connection) (*Store, error) {
	if connection == nil || connection.SQLDB() == nil {
		return nil, errors.New("ai/sqlstore: a live Lemmego SQL connection is required")
	}
	dialect, ok := migration.NormaliseDialect(string(connection.Dialect()))
	if !ok {
		return nil, fmt.Errorf("ai/sqlstore: unsupported SQL dialect %q", connection.Dialect())
	}
	return &Store{pool: connection.SQLDB(), dialect: dialect}, nil
}

// Migration returns the schema migration registered by this package. The
// package registers it automatically when imported into an application.
func Migration() *migration.Migration {
	return &migration.Migration{
		Version: migrationVersion,
		Up: func(tx *sql.Tx) error {
			dialect := migration.GetMigrator().Dialect()
			query, err := createTableSQL(dialect)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(query); err != nil {
				return fmt.Errorf("ai/sqlstore: create conversation table: %w", err)
			}
			return nil
		},
		Down: func(tx *sql.Tx) error {
			if _, err := tx.Exec("DROP TABLE IF EXISTS " + tableName); err != nil {
				return fmt.Errorf("ai/sqlstore: drop conversation table: %w", err)
			}
			return nil
		},
	}
}

func init() {
	migration.GetMigrator().AddMigration(Migration())
}

func createTableSQL(dialect string) (string, error) {
	dialect, ok := migration.NormaliseDialect(dialect)
	if !ok {
		return "", fmt.Errorf("ai/sqlstore: unsupported migration dialect %q", dialect)
	}
	statement := `CREATE TABLE IF NOT EXISTS lemmego_ai_conversations (
		scope_hash CHAR(64) NOT NULL,
		id VARCHAR(255) NOT NULL,
		tenant_id VARCHAR(255) NOT NULL,
		participant_type VARCHAR(255) NOT NULL,
		participant_id VARCHAR(255) NOT NULL,
		agent VARCHAR(255) NOT NULL,
		messages TEXT NOT NULL,
		created_at BIGINT NOT NULL,
		updated_at BIGINT NOT NULL,
		PRIMARY KEY (scope_hash, id)
	)`
	return statement, nil
}

// Create inserts one conversation. The scope hash narrows lookups; every query
// also compares all original scope columns so a hash collision cannot cross a
// tenant or participant boundary.
func (s *Store) Create(ctx context.Context, conversation ai.Conversation) error {
	if err := validateContext(ctx); err != nil {
		return err
	}
	if s == nil || s.pool == nil {
		return errors.New("ai/sqlstore: store is not initialized")
	}
	if !validScope(conversation.Scope) {
		return ai.ErrConversationScope
	}
	if strings.TrimSpace(conversation.ID) == "" || strings.TrimSpace(conversation.Agent) == "" {
		return fmt.Errorf("%w: conversation id and agent are required", ai.ErrInvalidInput)
	}
	conversation = normalizeConversation(conversation)
	messages, err := json.Marshal(conversation.Messages)
	if err != nil {
		return fmt.Errorf("ai/sqlstore: encode conversation messages: %w", err)
	}
	var exists int
	err = s.pool.QueryRowContext(ctx, s.bind(`SELECT 1 FROM lemmego_ai_conversations WHERE scope_hash = ? AND id = ? AND tenant_id = ? AND participant_type = ? AND participant_id = ?`),
		scopeHash(conversation.Scope), conversation.ID, conversation.Scope.TenantID, conversation.Scope.ParticipantType, conversation.Scope.ParticipantID).Scan(&exists)
	if err == nil {
		return fmt.Errorf("%w: %q", ai.ErrConversationExists, conversation.ID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("ai/sqlstore: check existing conversation: %w", err)
	}
	_, err = s.pool.ExecContext(ctx, s.bind(`INSERT INTO lemmego_ai_conversations (scope_hash, id, tenant_id, participant_type, participant_id, agent, messages, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		scopeHash(conversation.Scope), conversation.ID, conversation.Scope.TenantID, conversation.Scope.ParticipantType,
		conversation.Scope.ParticipantID, conversation.Agent, string(messages), conversation.CreatedAt.UnixNano(), conversation.UpdatedAt.UnixNano())
	if err != nil {
		return fmt.Errorf("ai/sqlstore: create conversation: %w", err)
	}
	return nil
}

// Load reads a conversation only when all scope fields match.
func (s *Store) Load(ctx context.Context, scope ai.ConversationScope, id string) (ai.Conversation, error) {
	if err := validateContext(ctx); err != nil {
		return ai.Conversation{}, err
	}
	if s == nil || s.pool == nil {
		return ai.Conversation{}, errors.New("ai/sqlstore: store is not initialized")
	}
	if !validScope(scope) || strings.TrimSpace(id) == "" {
		return ai.Conversation{}, ai.ErrConversationScope
	}
	var conversation ai.Conversation
	var messages string
	var createdAt, updatedAt int64
	err := s.pool.QueryRowContext(ctx, s.bind(`SELECT agent, messages, created_at, updated_at FROM lemmego_ai_conversations WHERE scope_hash = ? AND id = ? AND tenant_id = ? AND participant_type = ? AND participant_id = ?`),
		scopeHash(scope), id, scope.TenantID, scope.ParticipantType, scope.ParticipantID).Scan(&conversation.Agent, &messages, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ai.Conversation{}, ai.ErrConversationNotFound
	}
	if err != nil {
		return ai.Conversation{}, fmt.Errorf("ai/sqlstore: load conversation: %w", err)
	}
	if err := json.Unmarshal([]byte(messages), &conversation.Messages); err != nil {
		return ai.Conversation{}, fmt.Errorf("ai/sqlstore: decode conversation messages: %w", err)
	}
	conversation.ID, conversation.Scope = id, scope
	conversation.CreatedAt = time.Unix(0, createdAt).UTC()
	conversation.UpdatedAt = time.Unix(0, updatedAt).UTC()
	return conversation, nil
}

// Append adds messages using compare-and-swap updates so concurrent turns do
// not overwrite one another's message history.
func (s *Store) Append(ctx context.Context, scope ai.ConversationScope, id string, messages []ai.Message) error {
	if err := validateContext(ctx); err != nil {
		return err
	}
	if s == nil || s.pool == nil {
		return errors.New("ai/sqlstore: store is not initialized")
	}
	if !validScope(scope) || strings.TrimSpace(id) == "" {
		return ai.ErrConversationScope
	}
	if len(messages) == 0 {
		return fmt.Errorf("%w: at least one conversation message is required", ai.ErrInvalidInput)
	}
	for attempt := 0; attempt < appendRetries; attempt++ {
		conversation, err := s.Load(ctx, scope, id)
		if err != nil {
			return err
		}
		previous, err := json.Marshal(conversation.Messages)
		if err != nil {
			return fmt.Errorf("ai/sqlstore: encode prior messages: %w", err)
		}
		conversation.Messages = append(conversation.Messages, cloneMessages(messages)...)
		now := time.Now().UTC()
		if !now.After(conversation.UpdatedAt) {
			now = conversation.UpdatedAt.Add(time.Nanosecond)
		}
		next, err := json.Marshal(conversation.Messages)
		if err != nil {
			return fmt.Errorf("ai/sqlstore: encode appended messages: %w", err)
		}
		result, err := s.pool.ExecContext(ctx, s.bind(`UPDATE lemmego_ai_conversations SET messages = ?, updated_at = ? WHERE scope_hash = ? AND id = ? AND tenant_id = ? AND participant_type = ? AND participant_id = ? AND messages = ?`),
			string(next), now.UnixNano(), scopeHash(scope), id, scope.TenantID, scope.ParticipantType, scope.ParticipantID, string(previous))
		if err != nil {
			return fmt.Errorf("ai/sqlstore: append conversation: %w", err)
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("ai/sqlstore: inspect appended conversation: %w", err)
		}
		if changed == 1 {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return errors.New("ai/sqlstore: conversation changed during every append attempt")
}

// Delete removes a conversation only when every scope column matches.
func (s *Store) Delete(ctx context.Context, scope ai.ConversationScope, id string) error {
	if err := validateContext(ctx); err != nil {
		return err
	}
	if s == nil || s.pool == nil {
		return errors.New("ai/sqlstore: store is not initialized")
	}
	if !validScope(scope) || strings.TrimSpace(id) == "" {
		return ai.ErrConversationScope
	}
	result, err := s.pool.ExecContext(ctx, s.bind(`DELETE FROM lemmego_ai_conversations WHERE scope_hash = ? AND id = ? AND tenant_id = ? AND participant_type = ? AND participant_id = ?`),
		scopeHash(scope), id, scope.TenantID, scope.ParticipantType, scope.ParticipantID)
	if err != nil {
		return fmt.Errorf("ai/sqlstore: delete conversation: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("ai/sqlstore: inspect deleted conversation: %w", err)
	}
	if changed == 0 {
		return ai.ErrConversationNotFound
	}
	return nil
}

func (s *Store) bind(query string) string {
	if s.dialect != "postgres" && s.dialect != "sqlserver" {
		return query
	}
	var builder strings.Builder
	index := 0
	for _, char := range query {
		if char == '?' {
			index++
			if s.dialect == "postgres" {
				fmt.Fprintf(&builder, "$%d", index)
			} else {
				fmt.Fprintf(&builder, "@p%d", index)
			}
			continue
		}
		builder.WriteRune(char)
	}
	return builder.String()
}

func validateContext(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("%w: context is required", ai.ErrInvalidInput)
	}
	return ctx.Err()
}

func validScope(scope ai.ConversationScope) bool {
	return strings.TrimSpace(scope.TenantID) != "" && strings.TrimSpace(scope.ParticipantType) != "" && strings.TrimSpace(scope.ParticipantID) != ""
}

func scopeHash(scope ai.ConversationScope) string {
	key := fmt.Sprintf("%d:%s%d:%s%d:%s", len(scope.TenantID), scope.TenantID, len(scope.ParticipantType), scope.ParticipantType, len(scope.ParticipantID), scope.ParticipantID)
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func normalizeConversation(conversation ai.Conversation) ai.Conversation {
	now := time.Now().UTC()
	if conversation.CreatedAt.IsZero() {
		conversation.CreatedAt = now
	} else {
		conversation.CreatedAt = conversation.CreatedAt.UTC()
	}
	if conversation.UpdatedAt.IsZero() || conversation.UpdatedAt.Before(conversation.CreatedAt) {
		conversation.UpdatedAt = conversation.CreatedAt
	} else {
		conversation.UpdatedAt = conversation.UpdatedAt.UTC()
	}
	return conversation
}

func cloneMessages(messages []ai.Message) []ai.Message {
	cloned := make([]ai.Message, len(messages))
	for i, message := range messages {
		cloned[i] = message
		cloned[i].ToolCalls = append([]ai.ToolCall(nil), message.ToolCalls...)
		for j := range cloned[i].ToolCalls {
			cloned[i].ToolCalls[j].Arguments = append([]byte(nil), message.ToolCalls[j].Arguments...)
		}
		cloned[i].ContentParts = append([]ai.ContentPart(nil), message.ContentParts...)
		for j := range cloned[i].ContentParts {
			cloned[i].ContentParts[j].Media.Data = append([]byte(nil), message.ContentParts[j].Media.Data...)
		}
	}
	return cloned
}
