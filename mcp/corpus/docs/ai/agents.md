---
title: Agents
type: docs
prev: docs/ai/tools
next: docs/ai/conversations
weight: 139
sidebar:
  open: true
---

Once a feature has settled instructions, a chosen model and a set of tools,
you will want to call it from more than one place — a handler, a queued job, a
chat window. An **agent** packages those choices under one name: a Go type
that says what the assistant is told, which model it uses, and which tools it
gets. The **runtime** (`*ai.Runtime`) keeps the registered agents and runs
them by name.

## Generate an agent

```sh
lemmego gen ai-agent incident_triage
```

This writes `internal/ai/agents/incident_triage_agent.go`. Add `--dir
support/triage` to put it in a package below that directory. The file holds a
type with the three methods every agent needs, with placeholders for the
instructions and the model. Filled in, it looks like this:

```go
package agents

import (
    "context"

    "lemmego.org/ai"
)

type IncidentTriageAgent struct{}

func (IncidentTriageAgent) Name() string { return "incident_triage" }

func (IncidentTriageAgent) Instructions(context.Context) (string, error) {
    return "You sort incoming incident reports by severity and suggest an owner.", nil
}

func (IncidentTriageAgent) Model(context.Context) (string, error) {
    return "gpt-4o-mini", nil
}

var _ ai.Agent = IncidentTriageAgent{}
var _ ai.AgentModel = IncidentTriageAgent{}
```

| Method | Interface | |
|---|---|---|
| `Name()` | `ai.Agent` | The stable name you call it by. |
| `Instructions(ctx)` | `ai.Agent` | The standing instructions sent with every prompt. |
| `Model(ctx)` | `ai.AgentModel` | The model ID. Required — an agent without it fails when called. |

## Register it

Pass your agents to `aiprovider.Provider`, and they are registered when your
application boots:

```go
return &aiprovider.Provider{
    Default:   "openai",
    Providers: map[string]ai.Provider{"openai": openAI},
    Agents:    []ai.Agent{agents.IncidentTriageAgent{}},
}
```

You can also call `runtime.Register(agent)` yourself. Two agents with the same
name are refused with `ai.ErrAgentRegistered` rather than one silently
replacing the other.

## Call it

Fetch the runtime and send the agent a prompt:

```go
runtime, err := aiprovider.RequireRuntime(c.App())
if err != nil {
    return err
}

response, err := runtime.Prompt(c.RequestContext(), "incident_triage", report, 0)
if err != nil {
    return err
}
fmt.Println(response.Content)
```

`Stream` takes the same arguments plus a callback for text deltas, exactly
like [`Client.Stream`](/docs/ai/generating-text#stream-the-answer):

```go
response, err := runtime.Stream(ctx, "incident_triage", report, 0, func(delta string) error {
    _, err := io.WriteString(w, delta)
    return err
})
```

The last number is the [step limit](/docs/ai/tools#how-many-rounds-a-run-takes)
for the agent's tool loop; `0` uses the default. An agent without tools makes
a single call and ignores it.

An unknown name returns `ai.ErrAgentNotFound`. Each prompt is one fresh turn
with no history; to keep a running chat, use
[conversations](/docs/ai/conversations).

## Optional abilities

An agent gains abilities by implementing more methods. Add only the ones you
need:

| Method | Interface | |
|---|---|---|
| `Provider(ctx) (string, error)` | `ai.AgentProvider` | Use a model provider other than the default. |
| `Tools(ctx) ([]ai.Tool, error)` | `ai.AgentTools` | The [tools](/docs/ai/tools) this agent may call. |
| `Output() *ai.OutputSchema` | `ai.AgentOutput` | Answer in JSON matching a [schema](/docs/ai/generating-text#structured-answers). |
| `Skills(ctx) ([]ai.Skill, error)` | `ai.AgentSkills` | Extra instruction blocks. See [Subagents and skills](/docs/ai/subagents-and-skills). |

### Tools for the current user

You register an agent once, at boot, but its methods run on every call and
receive that call's context. So an agent's tools can be built for whoever is
asking. Put the user in the context in your handler, and read it back in
`Tools`:

```go
type userKey struct{}

type SupportAgent struct{}

func (SupportAgent) Name() string { return "support" }

func (SupportAgent) Instructions(context.Context) (string, error) {
    return "You help customers with their orders.", nil
}

func (SupportAgent) Model(context.Context) (string, error) { return "gpt-4o-mini", nil }

func (SupportAgent) Tools(ctx context.Context) ([]ai.Tool, error) {
    userID, ok := ctx.Value(userKey{}).(int64)
    if !ok {
        return nil, errors.New("support agent: no signed-in user in context")
    }
    tool, err := findOrderTool(userID)
    if err != nil {
        return nil, err
    }
    return []ai.Tool{tool}, nil
}
```

```go
ctx := context.WithValue(c.RequestContext(), userKey{}, user.ID)
response, err := runtime.Prompt(ctx, "support", question, 0)
```

`findOrderTool` is the tool from [Tools](/docs/ai/tools#build-a-tool). Each
caller gets a tool that can only reach their own orders, and a call with no
user fails instead of searching everyone's.

### Structured answers

An agent with `Output` answers in JSON; decode it as you would any response:

```go
func (IncidentTriageAgent) Output() *ai.OutputSchema {
    return &ai.OutputSchema{
        Name: "triage",
        Schema: json.RawMessage(`{
            "type": "object",
            "properties": {
                "severity": {"type": "string", "enum": ["low", "high", "critical"]},
                "owner":    {"type": "string"}
            },
            "required": ["severity", "owner"],
            "additionalProperties": false
        }`),
    }
}
```

```go
type triage struct {
    Severity string `json:"severity"`
    Owner    string `json:"owner"`
}

response, err := runtime.Prompt(ctx, "incident_triage", report, 0)
if err != nil {
    return err
}
result, err := response.Decode[triage]()
```

## Behaviour and limits

- An error from any agent method — `Instructions`, `Model`, `Tools` — stops the
  call and is returned as is.
- An agent with tools that pauses for [approval](/docs/ai/tools#tools-that-need-approval)
  returns `PendingApprovals` from `Prompt`. Continuing it needs the history,
  which `Prompt` does not keep — use a [conversation](/docs/ai/conversations)
  for agents with approval-required tools.
- When an agent has no tools, `Stream` calls the model provider directly, so
  [fallbacks and middleware](/docs/ai/reliability) do not apply to that call.
  `Prompt`, and `Stream` on an agent with tools, go through them as usual.

## Next steps

- [Conversations](/docs/ai/conversations) — multi-turn chats with an agent,
  saved per user.
- [Subagents and skills](/docs/ai/subagents-and-skills) — agents that hand
  work to other agents.
- [Background jobs](/docs/ai/background-jobs) — run an agent from a queued
  job.
