---
title: Subagents and skills
type: docs
prev: docs/ai/conversations
next: docs/ai/mcp-tools
weight: 141
sidebar:
  open: true
---

Two ways to grow an [agent](/docs/ai/agents) without stuffing everything into
one set of instructions:

- A **skill** is a block of extra instructions — your refund policy, your
  house style — that you attach to an agent when the current request needs it.
- A **subagent** is another registered agent that the first one can hand a
  subtask to, through a tool.

## Skills

Implement `Skills` on an agent and return the blocks this call needs. Each
`ai.Skill` has a `Name`, an optional `Description`, and its `Instructions`:

```go
func (SupportAgent) Skills(ctx context.Context) ([]ai.Skill, error) {
    skills := []ai.Skill{{
        Name:         "tone",
        Instructions: "Write in plain English. No more than three short paragraphs.",
    }}
    if plan, _ := ctx.Value(planKey{}).(string); plan == "enterprise" {
        skills = append(skills, ai.Skill{
            Name:         "enterprise-billing",
            Description:  "How invoicing works on the enterprise plan.",
            Instructions: "Enterprise customers are invoiced yearly and pay by bank transfer.",
        })
    }
    return skills, nil
}
```

The runtime appends each skill to the agent's instructions under its own
heading, `## Skill: <name>`, followed by the description and the
instructions.

Choose skills in code, from state you trust — the user's plan, the page they
are on — not from anything the user typed. A skill is text the model reads; it
grants no permission and enforces nothing. Anything that must hold, enforce in
your tools.

Each skill needs a `Name` and `Instructions`, and names must be unique within
the call. The instructions and all skills together may not exceed 64 KiB;
past that the call fails with `ai.ErrInvalidInput`.

## Subagents

`ai.NewSubagentTool` builds a tool named `delegate_to_agent`. When the model
calls it, it names one of the agents you allowed and writes a prompt; the
runtime runs that agent with the prompt, and its answer comes back as the
tool's result.

```go
type CoordinatorAgent struct {
    Runtime *ai.Runtime
}

func (CoordinatorAgent) Name() string { return "coordinator" }

func (CoordinatorAgent) Instructions(context.Context) (string, error) {
    return "Work out what the customer needs. Hand billing questions to billing " +
        "and incident reports to incident_triage.", nil
}

func (CoordinatorAgent) Model(context.Context) (string, error) { return "gpt-4o-mini", nil }

func (a CoordinatorAgent) Tools(context.Context) ([]ai.Tool, error) {
    delegate, err := ai.NewSubagentTool(a.Runtime, []string{"billing", "incident_triage"}, 5)
    if err != nil {
        return nil, err
    }
    return []ai.Tool{delegate}, nil
}
```

The arguments to `NewSubagentTool`:

| Argument | |
|---|---|
| `runtime` | The runtime the allowed agents are registered with. |
| `allowedAgents` | The only agents the model may pick. Each must already be registered. |
| `maxSteps` | The [step limit](/docs/ai/tools#how-many-rounds-a-run-takes) for each delegated run, from 1 to the client's ceiling. |

The coordinator needs the runtime, which `aiprovider.Provider` creates while
your application boots. So register the coordinator from a provider of your
own, listed after the AI provider:

```go
func Coordinator() app.Provider {
    return app.ProviderFunc(func(c *app.ProviderContext) error {
        runtime, err := aiprovider.RequireRuntime(c.App)
        if err != nil {
            return err
        }
        return runtime.Register(CoordinatorAgent{Runtime: runtime})
    })
}
```

### Approval and depth

Delegation **requires approval** by default, because the agent you delegate to
may have tools of its own. A coordinator's turn therefore pauses with a
pending `delegate_to_agent` call, which you approve as with
[any other tool](/docs/ai/tools#tools-that-need-approval). Run the coordinator
in a [conversation](/docs/ai/conversations) so `ResumeConversation` can
continue it.

When the agents you delegate to are safe to run unattended, drop the pause:

```go
delegate, err := ai.NewSubagentTool(runtime, []string{"billing"}, 5,
    ai.AllowAutomaticSubagents(),
)
```

A delegated agent can itself delegate, if you give it a subagent tool. The
chain is cut off at three levels (`ai.DefaultMaxSubagentDepth`); change it
for one tool with `ai.WithMaxSubagentDepth(n)`, from 1 to 10.

## Behaviour and limits

- The delegated agent sees only the prompt the model wrote for it — not the
  coordinator's history. Its final text is all the coordinator gets back.
- If the delegated agent pauses for an approval of its own, the coordinator's
  run fails with `ai.ErrSubagentNeedsApproval`. Approvals cannot be passed up
  through a delegation, so give delegated agents only tools that run without
  one, or call those agents directly.
- Going past the depth limit fails the run with an error wrapping
  `ai.ErrMaxSteps`.
- The model cannot name an agent outside `allowedAgents`: the tool's schema
  lists only those, and any other name is rejected before anything runs.

## Next steps

- [MCP tools](/docs/ai/mcp-tools) — give an agent another server's tools.
- [Conversations](/docs/ai/conversations) — resume a paused delegation.
