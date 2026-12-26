---
title: File tools
type: docs
prev: docs/ai/mcp-tools
next: docs/ai/retrieval
weight: 144
sidebar:
  open: true
---

`lemmego.org/ai/fsys` gives a model three ready-made [tools](/docs/ai/tools)
for working with files on one of your [storage disks](/docs/filesystem/):
`read_file`, `write_file` and `delete_file`. Every path the model uses is
relative to a folder you choose, and the model cannot leave it.

Reach for it when the model's job is a document — drafting a report into a
workspace folder, editing a template, tidying notes.

## Build the tools

`NewTools` takes a disk, the folder to confine the model to, and the largest
file size in bytes:

```go
import (
    "errors"
    "fmt"

    "lemmego.org/ai"
    aifsys "lemmego.org/ai/fsys"
    "lemmego.org/app"
)

func workspaceTools(a app.App, workspaceID int64) ([]ai.Tool, error) {
    files := a.FileSystem()
    if files == nil {
        return nil, errors.New("no filesystem is registered")
    }
    disk, err := files.Disk("local")
    if err != nil {
        return nil, err
    }
    root := fmt.Sprintf("workspaces/%d", workspaceID)
    return aifsys.NewTools(disk, root, 0)
}
```

Pass `0` as the size to use the default of 1 MiB (`aifsys.DefaultMaxFileBytes`).
`NewTools` takes any disk — `c.Disk`, `fs.Use`, `a.FileSystem().Disk` — and
each tool reads and writes on the context of the call that runs it.

Then attach the tools to a request or return them from an
[agent's `Tools`](/docs/ai/agents#tools-for-the-current-user).

{{< callout type="warning" >}}
**Take the folder from your authenticated session.** The root is the whole
boundary: a model working in `workspaces/7` cannot reach `workspaces/8`, but
only if `7` came from the signed-in user and not from the prompt.
{{< /callout >}}

## What each tool does

| Tool | Arguments | Approval |
|---|---|---|
| `read_file` | `path` | runs immediately |
| `write_file` | `path`, `content` | [requires approval](/docs/ai/tools#tools-that-need-approval) |
| `delete_file` | `path` | [requires approval](/docs/ai/tools#tools-that-need-approval) |

Writes and deletes pause the run until a person approves them, so a model
cannot overwrite or remove a file on its own.

## Behaviour and limits

- **Paths.** A path must be relative. An absolute path, a backslash, or a path
  that climbs out of the root with `..` is rejected. The root itself must be a
  relative folder that does not climb out either; `NewTools` returns
  `ai.ErrInvalidInput` otherwise.
- **Size.** Reading a file larger than the limit, or writing content larger
  than it, fails.
- **Missing files.** Reading a file that does not exist returns the disk's
  error, which ends the run like any [tool error](/docs/ai/tools#when-a-tool-fails).
- **Text only.** The tools pass file contents to the model as text. Use them
  for text files, not images or archives.
- There is no tool to list a folder. Tell the model which files exist, in the
  prompt or the agent's instructions.

## Next steps

- [Embeddings and retrieval](/docs/ai/retrieval) — let a model search
  documents by meaning.
- [File System](/docs/filesystem/) — configuring disks.
