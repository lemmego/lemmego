---
title: AI
type: docs
prev: docs/localization/
next: docs/oauth2/
weight: 136
sidebar:
  open: true
---

`lemmego/ai` is provider-neutral text generation for Lemmego applications: one request type,
one client, and a bounded tool loop. A model may only call the tools a request
attaches, and every tool decodes and validates its own arguments before it
runs.

```go
import (
    "lemmego.org/ai"
    aiprovider "lemmego.org/ai/provider"
)

client, err := aiprovider.Require(c.App())
response, err := client.Generate(ctx, ai.Request{
    Model:        "gpt-4o-mini",
    Instructions: "Summarise the feedback in one sentence.",
    Messages:     []ai.Message{{Role: ai.RoleUser, Content: body}},
})
```

## Install

```bash
go get lemmego.org/ai
```

There is no default endpoint. Construct each provider yourself and register
the set with `ai/provider`:

```go
import (
    "lemmego.org/ai"
    "lemmego.org/ai/openai"
    aiprovider "lemmego.org/ai/provider"
)

func AI() app.Provider {
    text, err := openai.New(openai.Config{
        APIKey:  config.MustEnv("AI_API_KEY", ""),
        BaseURL: config.MustEnv("AI_BASE_URL", ""), // empty is api.openai.com
    })
    if err != nil {
        return app.ProviderFunc(func(*app.ProviderContext) error { return err })
    }
    return &aiprovider.Provider{Default: "openai", Providers: map[string]ai.Provider{"openai": text}}
}
```

`aiprovider.Get` reports whether a client is registered, so an application
that runs without a key in development can leave the provider out and answer
its AI endpoints with "not configured" instead of failing to boot.
`aiprovider.Require` is the same with an error.

`ai/openai` speaks the Chat Completions protocol, which covers OpenAI and
compatible services. For DeepSeek, the dedicated `ai/deepseek` adapter also
exposes thinking mode and reasoning-effort settings:

```go
import "lemmego.org/ai/deepseek"

deepseekProvider, err := deepseek.New(deepseek.Config{
    APIKey:          config.MustEnv("DEEPSEEK_API_KEY", ""),
    Thinking:        deepseek.ThinkingDisabled,
    ReasoningEffort: deepseek.ReasoningEffortHigh,
})
```

Register it in `aiprovider.Provider.Providers` under a name such as `deepseek`,
then set `Request.Provider` to that name and choose a DeepSeek model for each
request. `openai.New` and `deepseek.New` both reject empty keys and unsafe base
URLs; plain HTTP is permitted only for localhost.

## Three ways to call

| Method | Tools | Use it for |
|---|---|---|
| `Generate` | returned, never run | one completion, or a loop you drive yourself |
| `Run` | run, up to `maxSteps` rounds | an agent that may look things up before answering |
| `Stream` | run, as `Run` | the same, sending text deltas to a callback |

`Request.Provider` picks a registered provider by name; empty is the
default. `Model` is required on every request — there is no default model,
because the right one is a decision per feature.

## Tools

```go
type lookup struct {
    Slug string `json:"slug"`
}

tool, err := ai.NewTool("find_feedback", "Look up one feedback post by slug.",
    json.RawMessage(`{"type":"object","properties":{"slug":{"type":"string"}},"required":["slug"],"additionalProperties":false}`),
    func(in lookup) error {
        if in.Slug == "" {
            return errors.New("slug is required")
        }
        return nil
    },
    func(ctx context.Context, in lookup) (string, error) { return findFeedback(ctx, in.Slug) },
)
```

The schema is what the model sees; `validate` is the authority. Arguments
are decoded strictly — an unknown field or a second JSON value is an error —
and `validate` runs before `execute`. Treat a tool's arguments as untrusted
input: the model chose them, and whatever text it read chose the model's
words. Scope every query a tool runs to the tenant and the user the request
belongs to, not to anything named in the arguments.

A tool's error ends the run with that error. A lookup that finds nothing is
an answer, not an error: return it as the tool's result text.

## Step limits

`Run` and `Stream` stop with `ai.ErrMaxSteps` when the model is still calling
tools after `maxSteps` rounds. Zero means `ai.DefaultMaxSteps` (10). Anything
above the client's ceiling — `ai.MaxToolSteps` (25) unless the provider sets
`MaxToolSteps` — is refused, so a step count read from a database row cannot
turn one prompt into an unbounded number of paid calls.

## Structured answers

Set `Request.Output` to get the final answer as JSON matching a schema, and
read it back with `ai.DecodeOutput[T]` (or `response.Decode[T]()`):

```go
response, err := client.Generate(ctx, ai.Request{
    Model:    model,
    Messages: messages,
    Output: &ai.OutputSchema{Name: "rewrite", Schema: json.RawMessage(`{
        "type": "object",
        "properties": {"title": {"type": "string"}, "body": {"type": "string"}},
        "required": ["title", "body"],
        "additionalProperties": false
    }`)},
})
out, err := ai.DecodeOutput[rewrite](response)
```

`ai/openai` sends the schema as a strict `json_schema` response format, which
needs every property listed in `required` and `additionalProperties: false`.
A compatible service that ignores the format still gets the instruction to
answer in JSON from your prompt, and `DecodeOutput` tolerates the Markdown
code fence some models wrap JSON in.

## Streaming to a browser

`Stream` calls `onText` with each delta as the provider sends it, on the
request's goroutine. Returning an error from `onText` cancels the run. To show
the answer as it arrives, publish each delta on a private [`lemmego/broadcast`](/docs/broadcast/)
channel the asking user is authorised for, and return the final answer from
the handler as usual. Usage is summed across every round of a tool loop;
endpoints that send no usage in a stream leave it zero.

## Limitations

- Embeddings, image generation and audio are not covered. Text, streaming,
  tool-calling and structured-output support varies by adapter.
- No retries. A failed provider call returns its error; retry, if at all, in
  the caller, where it is known whether the request was idempotent.
- No token counting before a call. `MaxTokens` caps the answer, not the prompt.
