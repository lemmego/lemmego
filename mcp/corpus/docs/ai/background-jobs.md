---
title: Background jobs
type: docs
prev: docs/ai/reliability
next: docs/localization/
weight: 147
sidebar:
  open: true
---

An agent can take a minute to answer — longer with tools. When nobody is
waiting on the page for the result, run it in a [queued job](/docs/queue)
instead of during the request: summarising a long thread overnight, triaging
every new ticket, drafting a weekly report.

A job is saved to the database as JSON and run later by a worker process. Your
API keys and agent definitions should not be saved with it, so
`lemmego.org/ai/tasker` hands the worker's own runtime to each job through
its context instead.

## Install the middleware

`aitasker.RuntimeMiddleware` is a **job middleware**: it runs around every job
and puts the runtime in the job's context. Install it from a provider listed
after the AI provider:

```go
import (
    aiprovider "lemmego.org/ai/provider"
    aitasker "lemmego.org/ai/tasker"
    "lemmego.org/app"
    "lemmego.org/tasker"
)

func AIJobs() app.Provider {
    return app.ProviderFunc(func(c *app.ProviderContext) error {
        runtime, err := aiprovider.RequireRuntime(c.App)
        if err != nil {
            return err
        }
        tasker.AddGlobalMiddleware(aitasker.RuntimeMiddleware(runtime))
        return nil
    })
}
```

Because it is a provider, every process that boots your providers installs
it — including the worker started by `lemmego run tasker:work`.

## Write the job

Read the runtime from the context in `Handle`:

```go
package jobs

import (
    "context"
    "errors"

    aitasker "lemmego.org/ai/tasker"
    "lemmego.org/tasker"
    "lemmego.org/tasker/queue"
)

type SummarizeThread struct {
    ThreadID int64 `json:"thread_id"`
}

func (j *SummarizeThread) Handle(ctx context.Context) error {
    runtime, ok := aitasker.RuntimeFromContext(ctx)
    if !ok {
        return errors.New("summarize thread: AI runtime is not configured in this worker")
    }

    thread, err := loadThread(ctx, j.ThreadID)
    if err != nil {
        return err
    }
    response, err := runtime.Prompt(ctx, "summarizer", thread.Text(), 5)
    if err != nil {
        return err
    }
    return saveSummary(ctx, j.ThreadID, response.Content)
}

func init() {
    queue.RegisterJob("*jobs.SummarizeThread", func() tasker.Job {
        return &SummarizeThread{}
    })
}
```

Then dispatch it from a handler:

```go
_, err := queue.Dispatch(c.RequestContext(), &jobs.SummarizeThread{ThreadID: thread.ID})
```

A job returns only an error, so save the result yourself — to the record it
belongs to, as `saveSummary` does — and let the page read it from there.

## Behaviour and limits

- **Put IDs in the payload, not content.** The payload is stored as JSON in
  your database. Store the thread's ID and load the text in `Handle`, rather
  than copying prompts into the job.
- **Retries repeat the model call.** A failed job is retried — three attempts
  by default — and each attempt pays for the model again. A job whose tools
  change things must be safe to run twice.
- **Approvals.** Nobody is there to approve a tool in a job. Give background
  agents tools that run without approval, or save the paused
  [conversation](/docs/ai/conversations) and let a person resume it from the
  page.
- **Conversations in jobs.** Put the conversation ID and the scope's IDs in the
  payload, rebuild the scope in `Handle`, and call
  `runtime.ContinueConversation` as a handler would.
- `RuntimeFromContext` reports `false` when the middleware is not installed —
  in a process that skipped the AI provider, for example.

## Next steps

- [Queue & Background Jobs](/docs/queue) — workers, retries, and scheduling.
- [Agents](/docs/ai/agents) — defining the agent a job runs.
