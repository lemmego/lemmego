---
title: Fallbacks, middleware and capabilities
type: docs
prev: docs/ai/media
next: docs/ai/background-jobs
weight: 147
sidebar:
  open: true
---

Model providers have outages, and every call costs money. This page covers
the client options for both: a **fallback** sends a failed call to another
model provider, and **middleware** wraps every call so you can time it, log
it, or adjust it. It also covers asking the client what a model provider can
do, and adding a model provider of your own.

## Check what a model provider can do

Each adapter declares its **capabilities** — the operations it can perform.
Check one before you offer a feature that needs it:

```go
if client.Supports("openai", ai.CapabilityImageGeneration) {
    // show the "Generate image" button
}

if err := client.RequireCapability("google", ai.CapabilityEmbeddings); err != nil {
    return err // wraps ai.ErrUnsupportedCapability
}
```

`client.ProviderDescriptors()` lists every registered model provider with its
capabilities, sorted by name — useful for a settings page.

| Constant | Operation |
|---|---|
| `ai.CapabilityText` | Generate text |
| `ai.CapabilityTextStreaming` | Stream text |
| `ai.CapabilityToolCalling` | Call tools |
| `ai.CapabilityStructuredOutput` | Answer to a JSON Schema |
| `ai.CapabilityImageInput` | Read images in a message |
| `ai.CapabilityAudioInput`, `ai.CapabilityVideoInput` | Read audio or video in a message |
| `ai.CapabilityImageGeneration` | `GenerateImage` |
| `ai.CapabilitySpeechSynthesis` | `SynthesizeSpeech` |
| `ai.CapabilityTranscription` | `Transcribe` |
| `ai.CapabilityEmbeddings` | `Embed` |
| `ai.CapabilityReranking` | `Rerank` |
| `ai.CapabilityClassification` | `Classify` |
| `ai.CapabilityProviderFiles` | `UploadFile`, `GetFile`, `DeleteFile` |

[Providers and setup](/docs/ai/providers#what-each-adapter-supports) lists what
each bundled adapter declares.

## Falling back to another model provider

`ai.WithFallbacks` names, for one model provider, the ones to try when it
fails:

```go
client, err := ai.NewClient("openai", map[string]ai.Provider{
    "openai":    openAI,
    "anthropic": claude,
}, ai.WithFallbacks("openai", "anthropic"))
```

When a call to `openai` returns an error, the client sends the same request to
`anthropic`; with more fallbacks listed, it tries each in order and returns
the last error if all fail. Once a fallback answers, the rest of that tool
loop stays with it.

The client moves on only when it is safe to:

- **Not after streaming has started.** Once a delta has reached your callback,
  a failure is returned as is — a second model provider would repeat the
  first part of the answer.
- **Not after tool calls.** A response that already asked for tools is not
  retried elsewhere.
- **Not after cancellation.** A cancelled context is returned at once.
- **Not to a fallback that cannot do the job.** A fallback that lacks a
  capability the request needs — streaming, tools, structured output, image
  input — is skipped.

{{< callout type="warning" >}}
**The fallback receives the same `Model`.** A model ID from one model provider
means nothing to another. Either fall back between endpoints serving the same
models — two OpenAI-compatible gateways — or rewrite the model in
[middleware](#swap-the-model-for-a-fallback), as below.
{{< /callout >}}

## Wrap every call

A **middleware** is a function that receives the next step in the call and
returns a replacement for it — the same idea as
[HTTP middleware](/docs/http/middleware), applied to calls to a model
provider:

```go
func timing(next ai.ProviderCall) ai.ProviderCall {
    return func(ctx context.Context, request ai.Request, onText func(string) error) (ai.Response, error) {
        started := time.Now()
        response, err := next(ctx, request, onText)
        slog.InfoContext(ctx, "model call",
            "provider", request.Provider,
            "model", request.Model,
            "duration", time.Since(started),
            "input_tokens", response.Usage.InputTokens,
            "output_tokens", response.Usage.OutputTokens,
            "error", err,
        )
        return response, err
    }
}
```

```go
client, err := ai.NewClient("openai", providers, ai.WithMiddleware(timing))
```

Middleware runs once per call to a model provider — every step of a tool
loop, and every fallback attempt separately, so `request.Provider` tells you
which one answered. `onText` is `nil` for a call that does not stream. With
several middleware, the first one listed is the outermost.

Keep prompts, answers and tool results out of your logs unless your privacy
policy allows them. Token counts and timings are usually what you need.

### Swap the model for a fallback

Middleware sees the request after the client picks a model provider, so it can
set the model that provider understands:

```go
func modelFor(models map[string]string) ai.ProviderMiddleware {
    return func(next ai.ProviderCall) ai.ProviderCall {
        return func(ctx context.Context, request ai.Request, onText func(string) error) (ai.Response, error) {
            if model, ok := models[request.Provider]; ok {
                request.Model = model
            }
            return next(ctx, request, onText)
        }
    }
}
```

```go
client, err := ai.NewClient("openai", providers,
    ai.WithFallbacks("openai", "anthropic"),
    ai.WithMiddleware(modelFor(map[string]string{"anthropic": "claude-sonnet-4-5"})),
)
```

Every call that reaches `anthropic` now uses that model, including a request
that named `anthropic` itself — so use this when the provider serves only as a
fallback.

## Register a client with options

`aiprovider.Provider` builds its client without fallbacks or middleware. To
use them, register the client and runtime from a provider of your own.
`aiprovider.Require` and `aiprovider.RequireRuntime` find them the same way:

```go
func AI() app.Provider {
    return app.ProviderFunc(func(c *app.ProviderContext) error {
        // The keys are fields of your configs.Settings, read from .env with
        // the rest of the application's configuration.
        settings := app.Get[*configs.Settings](c)
        openAI, err := openai.New(openai.Config{APIKey: settings.OpenAIKey})
        if err != nil {
            return err
        }
        claude, err := anthropic.New(anthropic.Config{APIKey: settings.AnthropicKey})
        if err != nil {
            return err
        }

        client, err := ai.NewClient("openai",
            map[string]ai.Provider{"openai": openAI, "anthropic": claude},
            ai.WithFallbacks("openai", "anthropic"),
            ai.WithMiddleware(timing, modelFor(map[string]string{"anthropic": "claude-sonnet-4-5"})),
            ai.WithMaxToolSteps(40),
        )
        if err != nil {
            return err
        }
        if err := c.Register[*ai.Client](client); err != nil {
            return err
        }

        runtime, err := ai.NewRuntime(client)
        if err != nil {
            return err
        }
        if err := runtime.Register(agents.IncidentTriageAgent{}); err != nil {
            return err
        }
        return c.Register[*ai.Runtime](runtime)
    })
}
```

`ai.WithMaxToolSteps` replaces the ceiling of 25 on a
[tool loop's steps](/docs/ai/tools#how-many-rounds-a-run-takes).

## Write your own model provider

Anything that implements `ai.Provider` can be registered alongside the bundled
adapters:

```go
// in package ai
type Provider interface {
    Generate(context.Context, Request) (Response, error)
    Stream(context.Context, Request, func(string) error) (Response, error)
}
```

To offer more than text, also implement `Capabilities() []ai.Capability`
(`ai.CapabilityReporter`) and the interface for each operation you declare:
`ai.ImageGenerator`, `ai.SpeechSynthesizer`, `ai.Transcriber`, `ai.Embedder`,
`ai.Reranker`, `ai.Classifier` or `ai.FileProvider`. The client calls an
operation only on a model provider that declares its capability.

Here is a reranker backed by a scoring function you supply — a call to a
reranking service, say:

```go
type ScoreReranker struct {
    Score func(ctx context.Context, query, text string) (float64, error)
}

func (ScoreReranker) Capabilities() []ai.Capability {
    return []ai.Capability{ai.CapabilityReranking}
}

func (ScoreReranker) Generate(context.Context, ai.Request) (ai.Response, error) {
    return ai.Response{}, ai.ErrUnsupportedCapability
}

func (ScoreReranker) Stream(context.Context, ai.Request, func(string) error) (ai.Response, error) {
    return ai.Response{}, ai.ErrUnsupportedCapability
}

func (r ScoreReranker) Rerank(ctx context.Context, request ai.RerankRequest) ([]ai.RankedDocument, ai.Usage, error) {
    ranked := make([]ai.RankedDocument, len(request.Documents))
    for i, doc := range request.Documents {
        score, err := r.Score(ctx, request.Query, doc.Content)
        if err != nil {
            return nil, ai.Usage{}, err
        }
        ranked[i] = ai.RankedDocument{Document: doc, Score: score, Index: i}
    }
    slices.SortFunc(ranked, func(a, b ai.RankedDocument) int { return cmp.Compare(b.Score, a.Score) })
    if request.Limit > 0 && request.Limit < len(ranked) {
        ranked = ranked[:request.Limit]
    }
    return ranked, ai.Usage{}, nil
}
```

Register it under a name and call it with `Provider: "reranker"`:

```go
providers := map[string]ai.Provider{
    "openai":   openAI,
    "reranker": ScoreReranker{Score: scoreWithMyService},
}
```

A model provider without `Capabilities` declares nothing: `Generate` and
`Stream` still reach it, but every other operation is refused, and the client
cannot tell whether it suits as a fallback, so it never skips it.

## Behaviour and limits

- **Text only.** Fallbacks and middleware apply to text calls — `Generate`,
  `Run`, `Stream`, `Resume` and the agent methods built on them. Images,
  speech, transcription, embeddings, reranking, classification and files go
  straight to the named model provider.
- **Streaming agents without tools.** `Runtime.Stream` and the streaming
  conversation methods call the model provider directly when the agent has no
  tools, so neither fallbacks nor middleware run for those calls.
- **Configuration errors.** A fallback naming an unregistered model provider,
  a duplicate in the chain, or a `nil` middleware makes `ai.NewClient` return
  `ai.ErrInvalidInput`, so the mistake surfaces at boot.

## Next steps

- [Background jobs](/docs/ai/background-jobs) — run agents in a queue worker.
- [Observability](/docs/observe/) — see what one request did.
