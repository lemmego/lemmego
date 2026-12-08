package sqlstore_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"lemmego.org/ai"
	"lemmego.org/ai/sqlstore"
	"lemmego.org/db"
	"lemmego.org/migration"
)

type sqliteConnection struct{ pool *sql.DB }

func (c sqliteConnection) SQLDB() *sql.DB    { return c.pool }
func (sqliteConnection) Dialect() db.Dialect { return db.SQLite }
func (sqliteConnection) Name() string        { return "sqlite" }

func TestSQLStoreUsesTenantAndParticipantScope(t *testing.T) {
	pool, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	if _, err := migration.Init(pool, "sqlite"); err != nil {
		t.Fatal(err)
	}
	store, err := sqlstore.New(sqliteConnection{pool: pool})
	if err != nil {
		t.Fatal(err)
	}
	transaction, err := pool.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlstore.Migration().Up(transaction); err != nil {
		_ = transaction.Rollback()
		t.Fatal(err)
	}
	if err := transaction.Commit(); err != nil {
		t.Fatal(err)
	}
	scope := ai.ConversationScope{TenantID: "tenant-a", ParticipantType: "user", ParticipantID: "user-1"}
	conversation := ai.Conversation{ID: "conversation-1", Agent: "support", Scope: scope, Messages: []ai.Message{{Role: ai.RoleUser, Content: "hi"}}}
	if err := store.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(context.Background(), scope, conversation.ID, []ai.Message{{Role: ai.RoleAssistant, Content: "hello"}}); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(context.Background(), scope, conversation.ID)
	if err != nil || len(loaded.Messages) != 2 || loaded.Messages[1].Content != "hello" {
		t.Fatalf("loaded = %+v, error = %v", loaded, err)
	}
	otherScope := scope
	otherScope.ParticipantID = "user-2"
	if _, err := store.Load(context.Background(), otherScope, conversation.ID); !errors.Is(err, ai.ErrConversationNotFound) {
		t.Fatalf("cross-participant load error = %v", err)
	}
	if err := store.Delete(context.Background(), otherScope, conversation.ID); !errors.Is(err, ai.ErrConversationNotFound) {
		t.Fatalf("cross-participant delete error = %v", err)
	}
	if err := store.Delete(context.Background(), scope, conversation.ID); err != nil {
		t.Fatal(err)
	}
}

type unknownConnection struct{ sqliteConnection }

func (unknownConnection) Dialect() db.Dialect { return db.DialectUnknown }

func TestSQLStoreRejectsMissingAndUnsupportedConnections(t *testing.T) {
	if _, err := sqlstore.New(nil); err == nil {
		t.Fatal("New accepted a nil connection")
	}
	pool, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := sqlstore.New(unknownConnection{sqliteConnection{pool: pool}}); err == nil {
		t.Fatal("New accepted an unknown dialect")
	}
}

func TestConversationMigrationRollsBackAndAppliesAgain(t *testing.T) {
	pool, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	if _, err := migration.Init(pool, "sqlite"); err != nil {
		t.Fatal(err)
	}
	for _, direction := range []struct {
		name  string
		apply func(*sql.Tx) error
	}{{"up", sqlstore.Migration().Up}, {"down", sqlstore.Migration().Down}, {"up again", sqlstore.Migration().Up}} {
		t.Run(direction.name, func(t *testing.T) {
			tx, err := pool.Begin()
			if err != nil {
				t.Fatal(err)
			}
			if err := direction.apply(tx); err != nil {
				_ = tx.Rollback()
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSQLStoreReportsDuplicateMissingAndCancelledOperations(t *testing.T) {
	pool, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	if _, err := migration.Init(pool, "sqlite"); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlstore.Migration().Up(tx); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	store, err := sqlstore.New(sqliteConnection{pool: pool})
	if err != nil {
		t.Fatal(err)
	}
	scope := ai.ConversationScope{TenantID: "tenant", ParticipantType: "user", ParticipantID: "1"}
	conversation := ai.Conversation{ID: "c1", Agent: "support", Scope: scope}
	if err := store.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(context.Background(), conversation); !errors.Is(err, ai.ErrConversationExists) {
		t.Fatalf("duplicate create error = %v", err)
	}
	if err := store.Append(context.Background(), scope, "missing", []ai.Message{{Role: ai.RoleUser, Content: "x"}}); !errors.Is(err, ai.ErrConversationNotFound) {
		t.Fatalf("missing append error = %v", err)
	}
	if err := store.Append(context.Background(), scope, "c1", nil); !errors.Is(err, ai.ErrInvalidInput) {
		t.Fatalf("empty append error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.Delete(ctx, scope, "c1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled delete error = %v", err)
	}
	if err := store.Delete(context.Background(), scope, "missing"); !errors.Is(err, ai.ErrConversationNotFound) {
		t.Fatalf("missing delete error = %v", err)
	}
}

func TestSQLStoreValidationAndCorruptTranscriptErrors(t *testing.T) {
	var nilStore *sqlstore.Store
	scope := ai.ConversationScope{TenantID: "tenant", ParticipantType: "user", ParticipantID: "1"}
	if err := nilStore.Create(context.Background(), ai.Conversation{}); err == nil {
		t.Fatal("nil store accepted Create")
	}
	if _, err := nilStore.Load(context.Background(), scope, "c1"); err == nil {
		t.Fatal("nil store accepted Load")
	}
	if err := nilStore.Append(context.Background(), scope, "c1", []ai.Message{{Role: ai.RoleUser, Content: "x"}}); err == nil {
		t.Fatal("nil store accepted Append")
	}
	if err := nilStore.Delete(context.Background(), scope, "c1"); err == nil {
		t.Fatal("nil store accepted Delete")
	}

	pool, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	if _, err := migration.Init(pool, "sqlite"); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlstore.Migration().Up(tx); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	store, err := sqlstore.New(sqliteConnection{pool: pool})
	if err != nil {
		t.Fatal(err)
	}
	for _, conversation := range []ai.Conversation{
		{ID: "", Agent: "support", Scope: scope},
		{ID: "c1", Agent: " ", Scope: scope},
		{ID: "c1", Agent: "support"},
	} {
		if err := store.Create(context.Background(), conversation); !errors.Is(err, ai.ErrInvalidInput) && !errors.Is(err, ai.ErrConversationScope) {
			t.Errorf("invalid Create error = %v", err)
		}
	}
	if _, err := store.Load(context.Background(), ai.ConversationScope{}, "c1"); !errors.Is(err, ai.ErrConversationScope) {
		t.Fatalf("invalid Load scope error = %v", err)
	}
	if _, err := store.Load(context.Background(), scope, " "); !errors.Is(err, ai.ErrConversationScope) {
		t.Fatalf("empty Load id error = %v", err)
	}
	if err := store.Append(context.Background(), ai.ConversationScope{}, "c1", []ai.Message{{Role: ai.RoleUser, Content: "x"}}); !errors.Is(err, ai.ErrConversationScope) {
		t.Fatalf("invalid Append scope error = %v", err)
	}
	if err := store.Delete(context.Background(), scope, " "); !errors.Is(err, ai.ErrConversationScope) {
		t.Fatalf("empty Delete id error = %v", err)
	}
	if err := store.Create(context.Background(), ai.Conversation{ID: "c1", Agent: "support", Scope: scope}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(`UPDATE lemmego_ai_conversations SET messages = '{' WHERE id = 'c1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(context.Background(), scope, "c1"); err == nil || !strings.Contains(err.Error(), "decode conversation messages") {
		t.Fatalf("corrupt transcript error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.Load(ctx, scope, "c1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled load error = %v", err)
	}
}
