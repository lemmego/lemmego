## When to use this skill

When calling a language model: a summary, a rewrite, an agent that looks
things up with tools, or an answer streamed into a page. `lemmego/ai` is one
request type and one client over provider adapters; `ai/openai` speaks the
Chat Completions protocol, which covers OpenAI and compatible services.

## Read the client; do not assume it is there

    client, ok := aiprovider.Get(c.App())
    if !ok {
        // answer 503 "AI is not configured" rather than failing later
    }

An application commonly leaves the provider unregistered when no API key is
set, so development boots without one. `Require` is the same with an error.
Never construct a provider inside a handler: the key belongs in the provider,
read once at boot.

## Every request names its model

`Request.Model` is required and there is no default. Read it from
configuration per feature — a writing assistant and an agent rarely want the
same one — rather than hard-coding a name that will be retired.

## Tool arguments are untrusted input

The model chose them, and any text it read — a customer's feedback post, a
help article — can steer what it chooses. So:

- Scope every query a tool runs to the tenant and user of the request, taken
  from the request context, never from an argument.
- Let `validate` enforce the application's rules. The JSON Schema only tells
  the model what to send; nothing checks the arguments against it.
- Return "not found" as the tool's result text. A tool error ends the whole
  run.

## Bound the loop

`Run(ctx, request, maxSteps)` refuses a step count above the client's ceiling
(`ai.MaxToolSteps`, 25, unless the provider sets `MaxToolSteps`). When a limit
is stored per record, raise the ceiling once on the provider rather than
clamping at each call site, and treat `ai.ErrMaxSteps` as an answer the user
should see, not a 500.

## Do not hold a transaction across a model call

A model call takes seconds. If the request runs inside a database
transaction — row-level security under `lemmego/tenancy` does — that
transaction and its connection are held for the whole call. Read what the
prompt needs first, call the model, and write the result afterwards; for long
runs, dispatch a job.

## Structured answers

    response, err := client.Generate(ctx, ai.Request{Model: model, Messages: messages,
        Output: &ai.OutputSchema{Name: "rewrite", Schema: schema}})
    out, err := ai.DecodeOutput[rewrite](response)

A strict schema needs every property in `required` and
`"additionalProperties": false`, or OpenAI rejects the request. Decode with
`DecodeOutput`, which tolerates the code fence some models add anyway; a plain
`json.Unmarshal` of `Content` fails on it.

## Streaming into a page

Pass `onText` to `Stream` and publish each delta on a private broadcast
channel authorised for the asking user — `private-tenant.{tenant}.….{user}` —
then return the final answer from the handler. Tag deltas with a request ID
the page generated, so two tabs asking at once do not interleave. Returning an
error from `onText` stops the run.
