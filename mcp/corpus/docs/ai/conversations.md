---
title: Conversations
type: docs
prev: docs/ai/agents
next: docs/ai/subagents-and-skills
weight: 140
sidebar:
  open: true
---

A model forgets everything between requests, so a chat only works if you send
the whole history every time. A **conversation** keeps that history for you:
one agent's messages with one person, saved in a **conversation store** and
loaded again for the next turn.

The runtime does the loading and saving. You choose where the history lives
and whose it is.

## Whose conversation it is

Every conversation belongs to a **scope** — a tenant and a participant:

```go
scope := ai.ConversationScope{
    TenantID:        "default",
    ParticipantType: "user",
    ParticipantID:   strconv.FormatInt(user.ID, 10),
}
```

All three fields are required. Every load, append and delete matches all
three, so one person can never read another's history, even by guessing its
ID: a conversation in someone else's scope answers `ai.ErrConversationNotFound`,
the same as one that does not exist.

If your application has one tenant, use a constant such as `"default"`. If it
is [multi-tenant](/docs/tenancy/), use the resolved tenant's ID.
`ParticipantType` lets users and, say, API clients share a store without
their IDs colliding.

{{< callout type="warning" >}}
**Build the scope from your authenticated session, never from the request
body or from a model.** The scope is the only thing between one user's history
and another's.
{{< /callout >}}

## Choose a store

| Store | Use it for |
|---|---|
| `ai.NewMemoryConversationStore()` | Tests and a single process in development. History is lost on restart and not shared between processes. |
| `sqlstore.New(connection)` from `lemmego.org/ai/sqlstore` | Production. Saves history in your application's database. |

### The SQL store

Importing `lemmego.org/ai/sqlstore` registers a migration that creates the
`lemmego_ai_conversations` table. Run it with your other migrations:

```sh
lemmego run migrate up
```

The store borrows your application's database connection rather than opening
its own, so the database connector must be registered before you use it — see
[the connection seam](/docs/database/connection-seam).
Build it from that connection:

```go
import (
    "errors"

    "lemmego.org/ai"
    "lemmego.org/ai/sqlstore"
    "lemmego.org/app"
    "lemmego.org/db"
)

func conversationStore(a app.App) (ai.ConversationStore, error) {
    connection, ok := db.Resolve(a)
    if !ok {
        return nil, errors.New("conversations need a database connection")
    }
    return sqlstore.New(connection)
}
```

`sqlstore.New` only keeps a reference to the pool, so calling it per request
costs nothing.

## Start a conversation

`StartConversation` sends the agent its first prompt and saves both sides:

```go
func StartChat(c app.Context) error {
    runtime, err := aiprovider.RequireRuntime(c.App())
    if err != nil {
        return err
    }
    store, err := conversationStore(c.App())
    if err != nil {
        return err
    }

    conversation, response, err := runtime.StartConversation(
        c.RequestContext(), store, scopeFor(c), "support",
        c.Request().FormValue("message"), 0,
    )
    if err != nil {
        return err
    }

    return c.JSON(app.M{"id": conversation.ID, "answer": response.Content})
}
```

`scopeFor` is your function that builds the scope from the signed-in user.
`conversation.ID` is a new random UUID; send it to the browser so the next
message can name it.

## Continue it

`ContinueConversation` loads the history, sends it with the new prompt to the
same agent, and appends the new turn:

```go
conversation, response, err := runtime.ContinueConversation(
    c.RequestContext(), store, scopeFor(c), c.Param("id"),
    c.Request().FormValue("message"), 0,
)
```

The agent is the one the conversation started with — it is stored with the
history, and you do not pass it again.

To stream the answer, use `StartConversationStream` and
`ContinueConversationStream`. They take the same arguments plus a callback for
the text deltas, as [`Runtime.Stream`](/docs/ai/agents#call-it) does.

## Approve a paused tool

When an agent calls a tool that [needs approval](/docs/ai/tools#tools-that-need-approval),
the turn is saved up to the pause and `response.PendingApprovals` lists the
waiting calls. Show them to the person, and when they decide, resume:

```go
conversation, response, err := runtime.ResumeConversation(
    c.RequestContext(), store, scopeFor(c), conversationID,
    map[string]bool{pendingCallID: true}, 0,
)
```

Note the order: the decisions come before the step limit. `true` runs the
tool, `false` declines it. The rest of the turn — and any further pause — is
saved to the same conversation.

## Read and delete

The store's own methods take the same scope:

```go
conversation, err := store.Load(ctx, scope, id)   // conversation.Messages is the history
err = store.Delete(ctx, scope, id)
```

`Load` returns `ai.ErrConversationNotFound` for an ID that does not exist or
belongs to another scope.

## Your own store

To keep history somewhere else, implement `ai.ConversationStore`:

```go
// in package ai
type ConversationStore interface {
    Create(context.Context, Conversation) error
    Load(context.Context, ConversationScope, string) (Conversation, error)
    Append(context.Context, ConversationScope, string, []Message) error
    Delete(context.Context, ConversationScope, string) error
}
```

Match all three scope fields in every method, return
`ai.ErrConversationNotFound` when nothing matches, and
`ai.ErrConversationExists` when `Create` is given an ID already in use.

## Behaviour and limits

- **A failed turn is not saved.** If the model call fails, nothing is
  appended, and the person can send the message again.
- **The whole history is sent every turn.** Nothing is trimmed or summarised.
  A long conversation costs more per turn and eventually exceeds the model's
  context window — start a new conversation, or keep your own trimmed copy.
- **Concurrent turns.** The SQL store appends with a compare-and-swap, so two
  turns arriving together both land instead of one overwriting the other. It
  retries five times, then returns an error.
- **Storage.** The SQL store keeps each conversation's messages as one JSON
  value and rewrites it on every append, including any images sent as inline
  bytes.
- A scope with an empty field returns `ai.ErrConversationScope`.

## Next steps

- [Subagents and skills](/docs/ai/subagents-and-skills) — agents that hand
  work to other agents.
- [Multi-tenancy](/docs/tenancy/) — resolving the tenant your scope uses.
