---
title: MCP tools
type: docs
prev: docs/ai/subagents-and-skills
next: docs/ai/file-tools
weight: 142
sidebar:
  open: true
---

The **Model Context Protocol** (MCP) is a standard way for a program to offer
tools to language models. A program that offers them is an **MCP server** —
there are servers for GitHub, for databases, for issue trackers, and you may
run your own. `lemmego.org/ai/mcp` turns the tools of a connected MCP server
into ordinary [tools](/docs/ai/tools) you can attach to a request or an
agent.

You connect to the server with the official Go SDK,
`github.com/modelcontextprotocol/go-sdk/mcp`, and hand the session to
`Tools` from `lemmego.org/ai/mcp`. Both packages are called `mcp`, so the
examples import the Lemmego one as `aimcp`.

## Connect and list the tools

```go
import (
    "context"
    "os/exec"

    "lemmego.org/ai"
    aimcp "lemmego.org/ai/mcp"

    "github.com/modelcontextprotocol/go-sdk/mcp"
)

func issueTrackerTools(ctx context.Context) ([]ai.Tool, *mcp.ClientSession, error) {
    mcpClient := mcp.NewClient(&mcp.Implementation{Name: "my-app", Version: "1.0.0"}, nil)

    session, err := mcpClient.Connect(ctx, &mcp.CommandTransport{
        Command: exec.Command("issue-tracker-mcp"),
    }, nil)
    if err != nil {
        return nil, nil, err
    }

    tools, err := aimcp.Tools(ctx, session, aimcp.WithNamePrefix("tracker"))
    if err != nil {
        session.Close()
        return nil, nil, err
    }
    return tools, session, nil
}
```

`CommandTransport` starts the server as a child process and talks to it over
its standard input and output. For a server reached over HTTP, use
`&mcp.StreamableClientTransport{Endpoint: "https://…"}` instead.

Attach the tools like any others:

```go
tools, session, err := issueTrackerTools(ctx)
if err != nil {
    return err
}
defer session.Close()

response, err := client.Run(ctx, ai.Request{
    Model:    "gpt-4o-mini",
    Messages: messages,
    Tools:    tools,
}, 0)
```

The session must stay open while the tools may run — close it after the run,
not before.

## Approval

Every MCP tool **requires approval** by default. Its effects happen on another
server, and nothing on your side can tell a harmless lookup from a deletion.
So a run that calls one pauses with `PendingApprovals`, and you continue it
with `Resume` as described in
[Tools that need approval](/docs/ai/tools#tools-that-need-approval).

When you trust the server and everything it can do, let its tools run
unattended:

```go
tools, err := aimcp.Tools(ctx, session, aimcp.AllowAutomaticExecution())
```

## Tool names

The model sees each remote tool under a normalised name: letters, digits and
`-` are kept, and every other run of characters becomes one `_`.
`WithNamePrefix("tracker")` puts `tracker_` in front, so `create issue` becomes
`tracker_create_issue`.

Use a prefix whenever an agent gets tools from more than one server — two
servers that both offer `search` would otherwise collide, and `aimcp.Tools`
returns an error rather than letting one replace the other. A name longer than
64 characters after normalising is also an error.

## Behaviour and limits

- **Results.** The tool's result is the server's whole reply, encoded as
  JSON. A server reporting a failure in its reply (`isError`) is passed to the
  model as a result, not raised as an error.
- **Errors end the run.** A broken connection or a reply larger than 1 MiB
  (`aimcp.MaxToolResultBytes`) stops the run with an error.
- **Arguments.** Your side checks only that the arguments are a JSON object.
  The server validates them against its own schema.
- **A snapshot of the tools.** `aimcp.Tools` lists the server's tools once. If
  the server adds tools later, call it again.
- **Authorization.** The server acts with whatever credentials it was started
  with, not as the user talking to your model. Give it only the access every
  one of your users may have, or start one per user.

## Next steps

- [File tools](/docs/ai/file-tools) — ready-made tools over your own storage.
- [Tools](/docs/ai/tools) — approval, step limits and errors in full.
