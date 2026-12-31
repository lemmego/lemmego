---
title: Tools
type: docs
prev: docs/ai/generating-text
next: docs/ai/rich-replies
weight: 139
sidebar:
  open: true
---

A model only knows what is in its training and in your request. It cannot
look up an order in your database or cancel a subscription. A **tool** lets it
ask you to: you describe a Go function — its name, what it does, the arguments
it takes — and when the model wants it, the model answers with a **tool call**
instead of text: "call `find_order` with `{"number": "A-1042"}`". Your code
runs the function, sends the result back, and the model carries on with what
it learned.

`Client.Run` does that back-and-forth for you. This page shows how to build a
tool, run it, bound the loop, and make a tool wait for a person's approval.

## Build a tool

`ai.NewTool` takes a name, a description for the model, a JSON Schema for the
arguments, a validation function and the function itself:

```go
type findOrderInput struct {
    Number string `json:"number"`
}

func findOrderTool(userID int64) (ai.Tool, error) {
    return ai.NewTool(
        "find_order",
        "Look up one of the current customer's orders by its order number.",
        json.RawMessage(`{
            "type": "object",
            "properties": {"number": {"type": "string"}},
            "required": ["number"],
            "additionalProperties": false
        }`),
        func(in findOrderInput) error {
            if in.Number == "" {
                return errors.New("number is required")
            }
            return nil
        },
        func(ctx context.Context, in findOrderInput) (string, error) {
            order, found, err := findOrder(ctx, userID, in.Number)
            if err != nil {
                return "", err
            }
            if !found {
                return "No order with that number belongs to this customer.", nil
            }
            return order.Summary(), nil
        },
    )
}
```

The type parameter — `findOrderInput` here — is what the arguments decode
into. The schema tells the model what to send; the validation function is
what your application actually enforces.

The user ID comes from your handler, not from the model. The model chooses
`number`; it never chooses whose orders are searched.

{{< callout type="warning" >}}
**Treat every argument as untrusted input.** A user can talk a model into
sending any value. Scope every lookup to the authenticated user and tenant you
closed over, exactly as you would a form field.
{{< /callout >}}

## Run it

Attach the tool to the request and call `Run`:

```go
tool, err := findOrderTool(user.ID)
if err != nil {
    return err
}

response, err := client.Run(ctx, ai.Request{
    Model:    "gpt-4o-mini",
    Messages: []ai.Message{{Role: ai.RoleUser, Content: "Where is order A-1042?"}},
    Tools:    []ai.Tool{tool},
}, 0)
if err != nil {
    return err
}
fmt.Println(response.Content)
```

`Run` sends the request, runs each tool call the model makes, sends the
results back, and repeats until the model answers in text. It returns that
final answer. Along the way:

- `response.Transcript` holds every message the loop added — the model's tool
  calls and your tools' results — so you can store or display them.
- `response.Usage` is the total across every call in the loop.

To see each tool as it finishes rather than at the end, set `OnToolResult`. It
is called with the call and the text the tool returned, in the order the tools
ran, from `Run`, `Stream`, and an approved call in `Resume`; it is never sent
to the provider:

```go
request.OnToolResult = func(ctx context.Context, call ai.ToolCall, result string) {
    activity.Record(ctx, call.Name, call.Arguments)
}
```

`Stream` runs the same loop and sends text deltas to its callback as they
arrive. `Generate`, by contrast, never runs a tool: it returns the model's
`ToolCalls` and leaves them to you.

## How many rounds a run takes

Each trip to the model is one **step**. The last argument to `Run` and
`Stream` is the most steps the loop may take:

| Value | Meaning |
|---|---|
| `0` | The default, 10 steps (`ai.DefaultMaxSteps`). |
| `1` to the ceiling | That many. |
| above the ceiling, or negative | `ai.ErrInvalidInput` before anything is sent. |

The ceiling is 25 (`ai.MaxToolSteps`). Raise or lower it once, for the whole
client, with `MaxToolSteps` on `aiprovider.Provider` or
[`ai.WithMaxToolSteps`](/docs/ai/reliability#register-a-client-with-options).
The ceiling exists so that a limit read from a request or a database row
cannot turn one prompt into hundreds of paid calls.

If the model is still calling tools when the steps run out, `Run` returns
`ai.ErrMaxSteps`.

## When a tool fails

| What happens | Result |
|---|---|
| Your function returns an error | The run stops and returns that error. |
| Your validation function returns an error | The run stops and returns it. |
| The arguments have an unknown field, a second JSON value, are not an object, or exceed 1 MiB | The run stops with an error. |
| The model calls a tool you did not attach | The run stops with `ai.ErrUnknownTool`. |

An error ends the whole run, so keep errors for real failures — the database
is down. When a lookup simply finds nothing, return a sentence saying so, as
`find_order` does above. That is useful information for the model, and it can
tell the user.

A run that stops on an error has still paid for the model calls it made.
Alongside the error, the response holds what those calls used and the turns
taken so far, so bill them as you would a run that finished:

```go
response, err := client.Run(ctx, request, 0)
recordUsage(ctx, response.Usage) // also when err is not nil
if err != nil {
    return err
}
```

This holds for every error after the first call to the model, including
`ai.ErrMaxSteps` and a cancelled context. An error found before anything is
sent, such as an invalid request, returns an empty response.

## Tools that need approval

Some tools should not run just because a model asked: refunding a payment,
deleting a record, sending an email. Add `ai.WithApprovalRequired()` and the
loop pauses before running the tool, so a person can approve or decline it.

```go
refund, err := ai.NewTool(
    "refund_order",
    "Refund one of the current customer's orders in full.",
    json.RawMessage(`{
        "type": "object",
        "properties": {"number": {"type": "string"}},
        "required": ["number"],
        "additionalProperties": false
    }`),
    func(in findOrderInput) error { return nil },
    func(ctx context.Context, in findOrderInput) (string, error) {
        return refundOrder(ctx, userID, in.Number)
    },
    ai.WithApprovalRequired(),
)
```

When the model calls `refund_order`, `Run` returns early, without an error:

```go
request := ai.Request{
    Model:    "gpt-4o-mini",
    Messages: []ai.Message{{Role: ai.RoleUser, Content: "Refund order A-1042."}},
    Tools:    []ai.Tool{refund},
}
response, err := client.Run(ctx, request, 0)
if err != nil {
    return err
}
if len(response.PendingApprovals) > 0 {
    // Keep the history so far, and ask the person.
    history := append(request.Messages, response.Transcript...)
    return askForApproval(history, response.PendingApprovals)
}
```

`PendingApprovals` lists the waiting tool calls; each has an `ID`, a `Name`
and the `Arguments` the model chose — show those to the person. Tools without
approval that the model called in the same step have already run, and their
results are in the transcript.

When the person decides, call `Resume` with the saved history, the same tools,
and one decision per pending call:

```go
request.Messages = history
response, err = client.Resume(ctx, request, 0, map[string]bool{
    pendingID: true, // true runs the tool; false declines it
})
```

An approved call runs. A declined call is answered with "The user declined
this action.", so the model can tell the user. The loop then continues as
`Run` would — and may pause again for another approval.

`Resume` returns `ai.ErrInvalidInput` unless it gets exactly one decision for
each pending call, and no decisions for calls that are not pending.

### Deciding at run time

When whether a tool needs approval is your user's setting, not something you
know when you write the tool, mark a copy with `With`:

```go
if settings.RequireApproval {
    refund, err = refund.With(ai.WithApprovalRequired())
    if err != nil {
        return err
    }
}
```

`With` leaves the original as it was. Give `Resume` the same marked tools the
run paused with: a pending call to a tool that no longer needs approval is
refused with `ai.ErrInvalidInput`.

If you keep the history in a [conversation](/docs/ai/conversations),
`Runtime.ResumeConversation` loads and saves it for you.

{{< callout type="info" >}}
**Approval is not authorization.** The pause gives a person the chance to say
no. Whether *this* person may approve a refund is still your handler's
decision — check it before you call `Resume`.
{{< /callout >}}

## Behaviour and limits

- A tool name is 1–64 characters of letters, digits, `_` and `-`, and must be
  unique within a request. The schema must be a JSON object with
  `"type": "object"`. `NewTool` returns `ai.ErrInvalidInput` otherwise.
- A request with up to 20 tools sends them as strict, so the provider holds
  the model to each schema. Anthropic refuses a request with more than 20
  strict tools, so past 20 none is sent as strict, for every provider; your
  validation function still checks every call.
- Tools run one after another, on the goroutine that called `Run`, in the
  order the model asked for them.
- A tool's result is a string. Return plain text or JSON — whatever the model
  reads best.
- Do not hold a database transaction open across `Run`. A run can take many
  seconds and several model calls; open a transaction inside the tool that
  writes, and commit it there.

## Next steps

- [Agents](/docs/ai/agents) — give a named assistant its own tools.
- [MCP tools](/docs/ai/mcp-tools) and [File tools](/docs/ai/file-tools) —
  ready-made tools.
