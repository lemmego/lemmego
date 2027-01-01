---
title: Providers and setup
type: docs
prev: docs/ai/
next: docs/ai/generating-text
weight: 137
sidebar:
  open: true
---

Each model provider has its own adapter package. You build one adapter per
model provider you use, give each a name, and register them together. Your
code then refers to a model provider by that name, never by its package.

| Package | Model provider | Constructor |
|---|---|---|
| `lemmego.org/ai/openai` | OpenAI, and any service that speaks OpenAI's Chat Completions API | `openai.New(openai.Config)` |
| `lemmego.org/ai/anthropic` | Anthropic | `anthropic.New(anthropic.Config)` |
| `lemmego.org/ai/google` | Google Gemini, with an API key | `google.New(google.Config)` |
| `lemmego.org/ai/deepseek` | DeepSeek | `deepseek.New(deepseek.Config)` |

## Configure an adapter

Every adapter's `Config` has the same three fields:

| Field | Default | |
|---|---|---|
| `APIKey` | — | Required. `New` returns an error when it is empty. The adapter never reads it from the environment for you. |
| `BaseURL` | the model provider's public API | Point it at a proxy, a gateway, or an OpenAI-compatible service. |
| `HTTPClient` | an `http.Client` with a 2-minute timeout | Supply your own for a different timeout or transport. |

```go
import (
    "lemmego.org/ai/anthropic"
    "lemmego.org/ai/google"
    "lemmego.org/ai/openai"
)

// env is the application's *config.Env: c.Env() in an app.Lazy builder, as
// on the overview page, where a missing key is reported at boot.
openAI, err := openai.New(openai.Config{APIKey: env.Require("OPENAI_API_KEY")})
if err != nil {
    return err
}
claude, err := anthropic.New(anthropic.Config{APIKey: env.Require("ANTHROPIC_API_KEY")})
if err != nil {
    return err
}
gemini, err := google.New(google.Config{APIKey: env.Require("GOOGLE_AI_API_KEY")})
if err != nil {
    return err
}
```

`BaseURL` must use HTTPS unless the host is `localhost`, `127.0.0.1` or `::1`,
and it cannot carry a username, password, query string or fragment. `New`
rejects anything else, so a mistyped endpoint fails at boot.

### OpenAI-compatible services

Many services and local model servers accept OpenAI's API. Use the `openai`
adapter and set `BaseURL` to the service's API root:

```go
local, err := openai.New(openai.Config{
    APIKey:  "unused-but-required",
    BaseURL: "http://localhost:11434/v1",
})
```

Text generation, streaming and tool calls work wherever the service follows
the Chat Completions API. Images, speech, transcription, embeddings and files
work only if the service implements those OpenAI endpoints as well.

### DeepSeek

The `deepseek` adapter adds two settings that apply to every request made
through it. Leave either empty to use DeepSeek's own default.

```go
import "lemmego.org/ai/deepseek"

ds, err := deepseek.New(deepseek.Config{
    APIKey:          env.Require("DEEPSEEK_API_KEY"),
    Thinking:        deepseek.ThinkingDisabled,
    ReasoningEffort: deepseek.ReasoningEffortHigh,
})
```

| Setting | Values |
|---|---|
| `Thinking` | `deepseek.ThinkingEnabled`, `deepseek.ThinkingDisabled` |
| `ReasoningEffort` | `deepseek.ReasoningEffortLow`, `deepseek.ReasoningEffortHigh`, `deepseek.ReasoningEffortMax` |

DeepSeek offers a JSON mode but does not enforce a JSON Schema, so when you
ask it for [structured output](/docs/ai/generating-text#structured-answers),
validate what you decode.

## Register several model providers

Put every adapter in the `Providers` map under the name you want to use for
it. `Default` names the one a request uses when it does not say:

```go
import (
    "lemmego.org/ai"
    aiprovider "lemmego.org/ai/provider"
)

return &aiprovider.Provider{
    Default: "openai",
    Providers: map[string]ai.Provider{
        "openai":    openAI,
        "anthropic": claude,
        "google":    gemini,
        "deepseek":  ds,
    },
}
```

A request picks a different one with `Provider`, and the model ID has to be
one that model provider knows:

```go
response, err := client.Generate(ctx, ai.Request{
    Provider: "anthropic",
    Model:    "claude-sonnet-4-5",
    Messages: []ai.Message{{Role: ai.RoleUser, Content: "Draft a release note."}},
})
```

A `Provider` name that is not registered returns `ai.ErrNoProvider`.

`aiprovider.Provider` has two more fields:

| Field | |
|---|---|
| `Agents` | [Agents](/docs/ai/agents) to register with the runtime at boot. |
| `MaxToolSteps` | The most model calls one [tool loop](/docs/ai/tools#how-many-rounds-a-run-takes) may make. Zero keeps the default ceiling of 25. |

## Reach the client and the runtime

`aiprovider.Provider` puts two values in the
[service container](/docs/glossary): the `*ai.Client`, which sends requests,
and the `*ai.Runtime`, which runs [agents](/docs/ai/agents). Fetch them with:

| Function | Returns |
|---|---|
| `aiprovider.Require(a)` | `(*ai.Client, error)` — an error if the provider is not registered |
| `aiprovider.Get(a)` | `(*ai.Client, bool)` |
| `aiprovider.RequireRuntime(a)` | `(*ai.Runtime, error)` |
| `aiprovider.GetRuntime(a)` | `(*ai.Runtime, bool)` |

In a handler, `a` is `c.App()`.

`aiprovider.Provider` depends on nothing else, so its place in
`LoadProviders` only matters to providers that read the client or runtime
during boot — list those after it.

## Make AI optional

An adapter refuses an empty API key. If you want your application to boot
without one — on a laptop, say — leave the provider out when the key is
missing:

```go
func AI() app.Provider {
    return app.Lazy(func(c *app.ConfigContext) app.Provider {
        key := c.Env().String("OPENAI_API_KEY", "")
        if key == "" {
            return nil // app.Lazy drops a nil provider
        }
        openAI, err := openai.New(openai.Config{APIKey: key})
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

```go
// bootstrap/providers.go
if p := AI(); p != nil {
    providers = append(providers, p)
}
```

Your handlers then use `aiprovider.Get` and answer with a clear "AI is not
configured" when it reports `false`.

## Use the client without an application

In a test or a standalone program, build the client and runtime yourself:

```go
client, err := ai.NewClient("openai", map[string]ai.Provider{"openai": openAI})
if err != nil {
    return err
}
runtime, err := ai.NewRuntime(client)
if err != nil {
    return err
}
```

`ai.NewClient` also takes options — fallbacks, middleware, and the tool-loop
ceiling — described in
[Fallbacks, middleware and capabilities](/docs/ai/reliability).

## What each adapter supports

Each adapter declares the operations it can perform. Asking an adapter for an
operation it does not declare — an image from `anthropic`, say — returns
`ai.ErrUnsupportedCapability` before any network request is made.

| | `openai` | `anthropic` | `google` | `deepseek` |
|---|---|---|---|---|
| Text and streaming | yes | yes | yes | yes |
| Tool calls | yes | yes | yes | yes |
| Structured output | yes | yes | yes | JSON mode, schema not enforced |
| Image input | yes | yes | yes | — |
| Image generation and editing | yes | — | — | — |
| Speech synthesis | yes | — | — | — |
| Transcription | yes | — | — | — |
| Embeddings | yes | — | — | — |
| Provider-managed files | yes | — | — | — |

A declaration covers the adapter, not every model behind it. A model that
cannot see images still fails when you send it one; check the model
provider's documentation for the model you pick.

## Behaviour and limits

- `MaxTokens` caps how much the model writes. Left at zero, the `anthropic`
  adapter sends 4,096, because Anthropic's API requires a value; the others
  leave it to the model provider.
- The `google` adapter uses API-key access to Gemini. Vertex AI credentials
  are not supported.
- A slow model can take longer than the default 2-minute HTTP timeout on a
  long answer. Pass an `HTTPClient` with a longer `Timeout` if you see
  deadline errors.

## Next steps

- [Generating text](/docs/ai/generating-text) — the request and response in
  full.
- [Fallbacks, middleware and capabilities](/docs/ai/reliability) — switching
  model provider when one fails, and checking capabilities at runtime.
