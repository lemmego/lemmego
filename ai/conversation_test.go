package ai_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"lemmego.org/ai"
)

func TestMemoryConversationStoreScopesAndClonesConversationData(t *testing.T) {
	store := ai.NewMemoryConversationStore()
	scope := ai.ConversationScope{TenantID: "tenant-a", ParticipantType: "user", ParticipantID: "user-7"}
	conversation := ai.Conversation{ID: "conversation-1", Agent: "support", Scope: scope, Messages: []ai.Message{{
		Role: ai.RoleUser, Content: "original", ContentParts: []ai.ContentPart{{Type: ai.ContentImage, Media: ai.Media{MIMEType: "image/png", Data: []byte{1, 2}}}},
		ToolCalls: []ai.ToolCall{{ID: "call-1", Name: "lookup", Arguments: []byte(`{"id":"7"}`)}},
	}}}
	if err := store.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	conversation.Messages[0].Content = "mutated input"
	loaded, err := store.Load(context.Background(), scope, conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Messages[0].Content != "original" || loaded.Messages[0].ContentParts[0].Media.Data[0] != 1 {
		t.Fatalf("stored messages were aliased: %+v", loaded.Messages)
	}
	loaded.Messages[0].ContentParts[0].Media.Data[0] = 9
	loaded.Messages[0].ToolCalls[0].Arguments[2] = 'X'
	reloaded, err := store.Load(context.Background(), scope, conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Messages[0].ContentParts[0].Media.Data[0] != 1 || string(reloaded.Messages[0].ToolCalls[0].Arguments) != `{"id":"7"}` {
		t.Fatalf("loaded messages were aliased: %+v", reloaded.Messages)
	}
	otherTenant := scope
	otherTenant.TenantID = "tenant-b"
	if _, err := store.Load(context.Background(), otherTenant, conversation.ID); !errors.Is(err, ai.ErrConversationNotFound) {
		t.Fatalf("cross-tenant load error = %v", err)
	}
}

func TestMemoryConversationStoreAppendsAndDeletesOnlyWithinScope(t *testing.T) {
	store := ai.NewMemoryConversationStore()
	scope := ai.ConversationScope{TenantID: "tenant-a", ParticipantType: "user", ParticipantID: "user-7"}
	if err := store.Create(context.Background(), ai.Conversation{ID: "c1", Agent: "support", Scope: scope}); err != nil {
		t.Fatal(err)
	}
	before, err := store.Load(context.Background(), scope, "c1")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	if err := store.Append(context.Background(), scope, "c1", []ai.Message{{Role: ai.RoleUser, Content: "hello"}, {Role: ai.RoleAssistant, Content: "hi"}}); err != nil {
		t.Fatal(err)
	}
	after, err := store.Load(context.Background(), scope, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Messages) != 2 || !after.UpdatedAt.After(before.UpdatedAt) {
		t.Fatalf("appended conversation = %+v; before updated=%v", after, before.UpdatedAt)
	}
	other := scope
	other.ParticipantID = "user-8"
	if err := store.Delete(context.Background(), other, "c1"); !errors.Is(err, ai.ErrConversationNotFound) {
		t.Fatalf("cross-participant delete error = %v", err)
	}
	if err := store.Delete(context.Background(), scope, "c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(context.Background(), scope, "c1"); !errors.Is(err, ai.ErrConversationNotFound) {
		t.Fatalf("load after delete error = %v", err)
	}
}

func TestMemoryConversationStoreRejectsInvalidAndCancelledOperations(t *testing.T) {
	store := ai.NewMemoryConversationStore()
	if err := store.Create(context.Background(), ai.Conversation{ID: "c1", Agent: "support"}); !errors.Is(err, ai.ErrConversationScope) {
		t.Fatalf("invalid scope error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	scope := ai.ConversationScope{TenantID: "tenant-a", ParticipantType: "user", ParticipantID: "user-7"}
	if err := store.Create(ctx, ai.Conversation{ID: "c1", Agent: "support", Scope: scope}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled create error = %v", err)
	}
	if err := store.Create(context.Background(), ai.Conversation{ID: "c1", Agent: "support", Scope: scope}); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(context.Background(), ai.Conversation{ID: "c1", Agent: "support", Scope: scope}); !errors.Is(err, ai.ErrConversationExists) {
		t.Fatalf("duplicate create error = %v", err)
	}
	if err := store.Append(context.Background(), scope, "c1", nil); !errors.Is(err, ai.ErrInvalidInput) {
		t.Fatalf("empty append error = %v", err)
	}
}
