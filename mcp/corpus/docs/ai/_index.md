---
title: AI SDK
type: docs
prev: docs/payments/
next: docs/ai/providers
weight: 136
sidebar:
  open: true
---

A **language model** is a service you send text to and get text back from:
you describe a task — "summarise this feedback in one sentence" — and it
writes the answer. Companies such as OpenAI, Anthropic, Google and DeepSeek
run these models behind HTTP APIs, and each API is shaped differently. These
pages call each of those services a **model provider**.

`lemmego.org/ai` is an SDK for building features on top of language models
without writing against any one model provider's API. You describe a request
in Lemmego types, and an **adapter** translates it for the model provider you
chose. On top of that it gives you the pieces a real feature needs:

| You want to | Use | Page |
|---|---|---|
| Ask a model for text, a stream of text, or JSON | `Client.Generate`, `Client.Stream`, `Request.Output` | [Generating text](/docs/ai/generating-text) |
| Let the model call your Go functions | `ai.NewTool`, `Client.Run` | [Tools](/docs/ai/tools) |
| Pause before a tool runs until a person approves it | `ai.WithApprovalRequired`, `Client.Resume` | [Tools](/docs/ai/tools#tools-that-need-approval) |
| Show the model's markdown safely, or reply with forms, quick replies and link cards | `ai/safetext`, `ai/parts`, `ai/forms` | [Rich replies and forms](/docs/ai/rich-replies) |
| Translate text or HTML, or tell which language a message is in | `ai/translate` | [Translating text and HTML](/docs/ai/translating) |
| Define a named assistant once and call it from anywhere | `ai.Agent`, `ai.Runtime` | [Agents](/docs/ai/agents) |
| Keep a chat history per user | `Runtime.StartConversation`, `ai/sqlstore` | [Conversations](/docs/ai/conversations) |
| Hand a subtask to another agent, or add domain instructions | `ai.NewSubagentTool`, `ai.Skill` | [Subagents and skills](/docs/ai/subagents-and-skills) |
| Give a model the tools of an MCP server | `ai/mcp` | [MCP tools](/docs/ai/mcp-tools) |
| Let a model read and write files in one folder | `ai/fsys` | [File tools](/docs/ai/file-tools) |
| Search your own documents by meaning | `Client.Embed`, `ai.Retriever` | [Embeddings and retrieval](/docs/ai/retrieval) |
| Generate images, speech, or a transcript | `Client.GenerateImage`, `Client.SynthesizeSpeech`, `Client.Transcribe` | [Images, audio and files](/docs/ai/media) |
| Fall back to another model provider, or wrap every call | `ai.WithFallbacks`, `ai.WithMiddleware` | [Fallbacks, middleware and capabilities](/docs/ai/reliability) |
| Run an agent in a queued job | `ai/tasker` | [Background jobs](/docs/ai/background-jobs) |

## Install

```sh
go get lemmego.org/ai
```

The adapters live in their own packages — `ai/openai`, `ai/anthropic`,
`ai/google` and `ai/deepseek` — and you import only the ones you use.

## Register it

In `bootstrap/providers.go`, build an adapter and hand it to
`aiprovider.Provider`, the [provider](/docs/glossary) that publishes the AI
client to the rest of your application:

```go
import (
    "lemmego.org/ai"
    "lemmego.org/ai/openai"
    aiprovider "lemmego.org/ai/provider"
    "lemmego.org/app"
)

func AI() app.Provider {
    // app.Lazy builds the provider once the environment can be read.
    return app.Lazy(func(c *app.ConfigContext) app.Provider {
        openAI, err := openai.New(openai.Config{
            APIKey: c.Env().Require("OPENAI_API_KEY"),
        })
        if err != nil {
            return app.ProviderFunc(func(*app.ProviderContext) error { return err })
        }
        return &aiprovider.Provider{
            Default:   "openai",
            Providers: map[string]ai.Provider{"openai": openAI},
        }
    })
}
```

Then add `AI()` to the list `LoadProviders` returns. `Require` reports an
unset `OPENAI_API_KEY` with every other configuration problem, so your
application stops at boot rather than on the first request.

## Your first request

In a handler, fetch the client and send a request. Every request names its
model: there is no default model, because which model a feature uses decides
what it costs and how it behaves.

```go
import (
    "lemmego.org/ai"
    aiprovider "lemmego.org/ai/provider"
    "lemmego.org/app"
)

func Summarize(c app.Context) error {
    client, err := aiprovider.Require(c.App())
    if err != nil {
        return err
    }

    response, err := client.Generate(c, ai.Request{
        Model:        "gpt-4o-mini",
        Instructions: "Summarise the customer's feedback in one sentence.",
        Messages: []ai.Message{
            {Role: ai.RoleUser, Content: c.Request().FormValue("feedback")},
        },
    })
    if err != nil {
        return err
    }

    return c.JSON(app.M{"summary": response.Content})
}
```

`response.Content` is the model's answer. [Generating text](/docs/ai/generating-text)
covers the rest of the request: conversation history, streaming, and asking
for JSON you can decode into a struct.

## Behaviour and limits

- **Nothing is retried.** A failed call returns its error. If you want a
  second model provider to take over, configure
  [fallbacks](/docs/ai/reliability#falling-back-to-another-model-provider).
- **Every loop is bounded.** A tool loop stops after 10 model calls by
  default and 25 at most, so one prompt cannot turn into an unbounded bill.
- **Authorization is yours.** The SDK never decides whether the current user
  may call an agent, read a conversation, or approve a tool. Check that in
  your handler before you call it, and build tools that only reach the
  current user's data.
- **Model output is untrusted input.** Tool arguments and JSON answers come
  from the model, and a user can steer the model. Validate them as you would a
  form submission.

## Next steps

- [Providers and setup](/docs/ai/providers) — every adapter, its options, and
  using several model providers at once.
- [Generating text](/docs/ai/generating-text) — streaming and structured
  answers.
- [Agents](/docs/ai/agents) — named assistants with their own instructions and
  tools.
