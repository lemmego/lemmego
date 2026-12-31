package ai

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// StartConversation runs one agent turn and persists its user and assistant
// messages inside the supplied tenant and participant scope.
func (r *Runtime) StartConversation(ctx context.Context, store ConversationStore, scope ConversationScope, agentName, prompt string, maxSteps int) (Conversation, Response, error) {
	if store == nil || !validConversationScope(scope) {
		return Conversation{}, Response{}, ErrConversationScope
	}
	_, request, err := r.request(ctx, agentName, prompt)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	response, err := r.execute(ctx, request, maxSteps, nil)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	conversation := Conversation{
		ID: uuid.NewString(), Agent: agentName, Scope: scope,
		Messages: appendTurn(request.Messages[0], response),
	}
	if err := store.Create(ctx, conversation); err != nil {
		return Conversation{}, Response{}, err
	}
	conversation, err = store.Load(ctx, scope, conversation.ID)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	return conversation, response, nil
}

// ContinueConversation loads history using the caller's full scope, invokes the
// same agent, and appends this turn only after generation succeeds.
func (r *Runtime) ContinueConversation(ctx context.Context, store ConversationStore, scope ConversationScope, id, prompt string, maxSteps int) (Conversation, Response, error) {
	if store == nil || !validConversationScope(scope) {
		return Conversation{}, Response{}, ErrConversationScope
	}
	conversation, err := store.Load(ctx, scope, id)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	_, request, err := r.request(ctx, conversation.Agent, prompt)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	request.Messages = append(cloneMessages(conversation.Messages), request.Messages...)
	response, err := r.execute(ctx, request, maxSteps, nil)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	newMessages := appendTurn(request.Messages[len(request.Messages)-1], response)
	if err := store.Append(ctx, scope, id, newMessages); err != nil {
		return Conversation{}, Response{}, err
	}
	conversation.Messages = append(conversation.Messages, cloneMessages(newMessages)...)
	conversation.UpdatedAt = time.Now().UTC()
	return conversation, response, nil
}

// StartConversationStream starts and persists a conversation while streaming
// text deltas to onText.
func (r *Runtime) StartConversationStream(ctx context.Context, store ConversationStore, scope ConversationScope, agentName, prompt string, maxSteps int, onText func(string) error) (Conversation, Response, error) {
	if onText == nil {
		return Conversation{}, Response{}, fmt.Errorf("%w: stream callback is required", ErrInvalidInput)
	}
	if store == nil || !validConversationScope(scope) {
		return Conversation{}, Response{}, ErrConversationScope
	}
	_, request, err := r.request(ctx, agentName, prompt)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	response, err := r.execute(ctx, request, maxSteps, onText)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	conversation := Conversation{
		ID: uuid.NewString(), Agent: agentName, Scope: scope,
		Messages: appendTurn(request.Messages[0], response),
	}
	if err := store.Create(ctx, conversation); err != nil {
		return Conversation{}, Response{}, err
	}
	conversation, err = store.Load(ctx, scope, conversation.ID)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	return conversation, response, nil
}

// ContinueConversationStream loads scoped history, streams a response, and
// persists the turn after the provider finishes successfully.
func (r *Runtime) ContinueConversationStream(ctx context.Context, store ConversationStore, scope ConversationScope, id, prompt string, maxSteps int, onText func(string) error) (Conversation, Response, error) {
	if onText == nil {
		return Conversation{}, Response{}, fmt.Errorf("%w: stream callback is required", ErrInvalidInput)
	}
	if store == nil || !validConversationScope(scope) {
		return Conversation{}, Response{}, ErrConversationScope
	}
	conversation, err := store.Load(ctx, scope, id)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	_, request, err := r.request(ctx, conversation.Agent, prompt)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	request.Messages = append(cloneMessages(conversation.Messages), request.Messages...)
	response, err := r.execute(ctx, request, maxSteps, onText)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	newMessages := appendTurn(request.Messages[len(request.Messages)-1], response)
	if err := store.Append(ctx, scope, id, newMessages); err != nil {
		return Conversation{}, Response{}, err
	}
	conversation.Messages = append(conversation.Messages, cloneMessages(newMessages)...)
	conversation.UpdatedAt = time.Now().UTC()
	return conversation, response, nil
}

// ResumeConversation applies an explicit approval decision to every pending
// tool call in a scoped conversation and continues the same agent turn.
func (r *Runtime) ResumeConversation(ctx context.Context, store ConversationStore, scope ConversationScope, id string, decisions map[string]bool, maxSteps int) (Conversation, Response, error) {
	if store == nil || !validConversationScope(scope) {
		return Conversation{}, Response{}, ErrConversationScope
	}
	conversation, err := store.Load(ctx, scope, id)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	_, request, err := r.agentRequest(ctx, conversation.Agent)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	request.Messages = cloneMessages(conversation.Messages)
	response, err := r.client.Resume(ctx, request, maxSteps, decisions)
	if err != nil {
		return Conversation{}, Response{}, err
	}
	newMessages := cloneMessages(response.Transcript)
	if len(response.PendingApprovals) == 0 {
		newMessages = append(newMessages, responseMessage(response))
	}
	if len(newMessages) > 0 {
		if err := store.Append(ctx, scope, id, newMessages); err != nil {
			return Conversation{}, Response{}, err
		}
		conversation.Messages = append(conversation.Messages, cloneMessages(newMessages)...)
		conversation.UpdatedAt = time.Now().UTC()
	}
	return conversation, response, nil
}

func (r *Runtime) execute(ctx context.Context, request Request, maxSteps int, onText func(string) error) (Response, error) {
	if onText != nil {
		if len(request.Tools) > 0 {
			return r.client.Stream(ctx, request, maxSteps, onText)
		}
		provider, prepared, err := r.client.prepare(request)
		if err != nil {
			return Response{}, err
		}
		if err := validateRequest(prepared); err != nil {
			return Response{}, err
		}
		response, err := provider.Stream(ctx, prepared, onText)
		if err != nil {
			return response, err
		}
		return withParts(ctx, prepared, response, nil), nil
	}
	if len(request.Tools) == 0 {
		return r.client.Generate(ctx, request)
	}
	return r.client.Run(ctx, request, maxSteps)
}

func responseMessage(response Response) Message {
	return Message{Role: RoleAssistant, Content: response.Content, ToolCalls: append([]ToolCall(nil), response.ToolCalls...)}
}

func appendTurn(user Message, response Response) []Message {
	messages := []Message{user}
	messages = append(messages, cloneMessages(response.Transcript)...)
	if len(response.PendingApprovals) == 0 {
		messages = append(messages, responseMessage(response))
	}
	return messages
}
