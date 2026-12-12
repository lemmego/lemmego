---
title: Generating text
type: docs
prev: docs/ai/providers
next: docs/ai/tools
weight: 137
sidebar:
  open: true
---

Everything you send a model is an `ai.Request`, and everything it sends back
is an `ai.Response`. This page covers the request in full, then the three ways
to send it: all at once, as a stream of text, or as JSON you decode into a Go
struct.

## Send a request

```go
client, err := aiprovider.Require(c.App())
if err != nil {
    return err
}

response, err := client.Generate(c.RequestContext(), ai.Request{
    Model:        "gpt-4o-mini",
    Instructions: "You answer questions about our billing plans. Be brief.",
    Messages: []ai.Message{
        {Role: ai.RoleUser, Content: "Can I pay yearly?"},
    },
})
if err != nil {
    return err
}
fmt.Println(response.Content)
```

The fields of `ai.Request`:

| Field | |
|---|---|
| `Model` | Required. The model ID, as the model provider spells it. |
| `Provider` | Which registered model provider to use. Empty uses the default. |
| `Instructions` | The standing instructions for the model — its role, tone and rules. Model providers call this the *system prompt*. |
| `Messages` | The conversation so far, oldest first. |
| `MaxTokens` | The most the model may write, in tokens. Zero leaves it to the adapter. |
| `Temperature` | How varied the answer is, from `0` (most predictable) to `2`. `nil` leaves it to the model provider. |
| `Tools` | Functions the model may ask to call. See [Tools](/docs/ai/tools). |
| `Output` | A JSON Schema the answer must match. See [Structured answers](#structured-answers). |

A **token** is the unit model providers count and bill by — roughly
three-quarters of an English word.

`Temperature` is a pointer so that "not set" and `0` differ:

```go
temperature := 0.2
request.Temperature = &temperature
```

## Messages and roles

A model has no memory between requests. To hold a conversation, you send the
whole history every time. Each `ai.Message` has a `Role` saying who wrote it:

| Role | Written by |
|---|---|
| `ai.RoleUser` | the person using your feature |
| `ai.RoleAssistant` | the model, in an earlier turn |
| `ai.RoleTool` | your code, answering a tool call — see [Tools](/docs/ai/tools) |

```go
messages := []ai.Message{
    {Role: ai.RoleUser, Content: "Can I pay yearly?"},
    {Role: ai.RoleAssistant, Content: "Yes — yearly billing saves two months."},
    {Role: ai.RoleUser, Content: "And can I switch back later?"},
}
```

If you want the history kept for you, per user, use
[conversations](/docs/ai/conversations) instead of building this slice
yourself.

## Read the response

| Field | |
|---|---|
| `Content` | The model's answer. |
| `Usage` | `InputTokens` and `OutputTokens`, as reported by the model provider. |
| `StopReason` | Why the model stopped, in the model provider's words — finished, out of tokens, and so on. |
| `Model` | The model that answered. |
| `ToolCalls` | Tool calls the model asked for. `Generate` returns them without running them. |
| `PendingApprovals`, `Transcript` | Used by tool loops. See [Tools](/docs/ai/tools). |

## Stream the answer

A long answer can take many seconds. Streaming sends you each piece of text as
the model writes it, so your user sees the answer grow instead of waiting for
all of it.

`Stream` takes a callback that receives each piece — a **delta**:

```go
func Ask(c app.Context) error {
    client, err := aiprovider.Require(c.App())
    if err != nil {
        return err
    }

    w := c.ResponseWriter()
    w.Header().Set("Content-Type", "text/plain; charset=utf-8")
    flusher, _ := w.(http.Flusher)

    _, err = client.Stream(c.RequestContext(), ai.Request{
        Model:    "gpt-4o-mini",
        Messages: []ai.Message{{Role: ai.RoleUser, Content: c.Request().FormValue("q")}},
    }, 0, func(delta string) error {
        if _, err := io.WriteString(w, delta); err != nil {
            return err
        }
        if flusher != nil {
            flusher.Flush()
        }
        return nil
    })
    return err
}
```

Return an error from the callback to stop the stream; `Stream` returns an
error wrapping it, so `errors.Is` finds yours. When the stream finishes, the returned `Response.Content` holds the
whole answer, so you can save it without stitching the deltas together.

The third argument is the tool-loop limit, used only when the request has
tools; `0` means the default. [Tools](/docs/ai/tools#how-many-rounds-a-run-takes)
explains it.

If the answer has to reach a page that is already open — a chat window, say —
publish the deltas over [Broadcast](/docs/broadcast/) instead of writing them
to the response.

## Structured answers

When your code, not a person, reads the answer, ask for JSON. Set `Output` to
an `ai.OutputSchema` — a name and a [JSON Schema](https://json-schema.org/)
describing the shape — and decode the answer into a struct:

```go
type triage struct {
    Category string `json:"category"`
    Urgent   bool   `json:"urgent"`
}

response, err := client.Generate(ctx, ai.Request{
    Model:    "gpt-4o-mini",
    Messages: []ai.Message{{Role: ai.RoleUser, Content: ticket}},
    Output: &ai.OutputSchema{
        Name: "triage",
        Schema: json.RawMessage(`{
            "type": "object",
            "properties": {
                "category": {"type": "string", "enum": ["billing", "bug", "other"]},
                "urgent":   {"type": "boolean"}
            },
            "required": ["category", "urgent"],
            "additionalProperties": false
        }`),
    },
})
if err != nil {
    return err
}

result, err := response.Decode[triage]()
if err != nil {
    return err
}
```

`ai.DecodeOutput[triage](response)` does the same as the method. Both accept
an answer wrapped in a Markdown code fence, which some models add even when
asked not to.

Some model providers enforce the schema strictly, and those require every
property to be listed in `required` and `"additionalProperties": false`. Write
every schema that way and it works everywhere.

{{< callout type="warning" >}}
**A schema shapes the answer; it does not validate it.** DeepSeek does not
enforce schemas at all, and a model can still choose a value your code does
not expect. Check the decoded struct before you act on it.
{{< /callout >}}

## Send an image

A message can carry images as well as text, for models that can see them. Put
them in `ContentParts`:

```go
message := ai.Message{
    Role: ai.RoleUser,
    ContentParts: []ai.ContentPart{
        {Type: ai.ContentText, Text: "What does this screenshot show?"},
        {Type: ai.ContentImage, Media: ai.Media{MIMEType: "image/png", Data: screenshot}},
    },
}
```

`ai.Media` takes exactly one of `Data` (the bytes) or `URL` (a link the model
provider fetches), plus a `MIMEType`. The `openai`, `anthropic` and `google`
adapters accept images; see [what each adapter supports](/docs/ai/providers#what-each-adapter-supports).

## Behaviour and limits

- **Errors.** A request without a model, a negative `MaxTokens`, or a
  `Temperature` outside 0–2 returns `ai.ErrInvalidInput` before anything is
  sent. A model provider's own failure comes back wrapped, as in
  `ai/openai: generation failed: …`.
- **No retries.** A failed call is not repeated. Retry in your code only when
  repeating the request is safe, or configure
  [fallbacks](/docs/ai/reliability#falling-back-to-another-model-provider).
- **Token counts.** The SDK does not count tokens before sending. `Usage`
  reports what the model provider returned, and is zero if it returned
  nothing.
- **Audio and video parts.** `ai.ContentAudio` and `ai.ContentVideo` exist for
  adapters that support them; the bundled adapters reject them with
  `ai.ErrUnsupportedCapability`.
- **Cancellation.** Every call takes a `context.Context`. When the request's
  context is cancelled — the user closes the tab — the call stops.

## Next steps

- [Tools](/docs/ai/tools) — let the model call your Go functions.
- [Agents](/docs/ai/agents) — package instructions, model and tools under one
  name.
