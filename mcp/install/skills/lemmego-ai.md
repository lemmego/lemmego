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

## Never render the model's text as HTML

Anything the model read can steer what it writes, markup included. Parse its
answer with `ai/safetext` and render the tree, never the string:

    nodes := safetext.Parse(answer, safetext.LinkPolicy{AllowHost: safetext.Hosts("help.acme.com")})
    page := safetext.HTML(nodes)       // escaped, links rel="noopener noreferrer nofollow"
    mail := safetext.PlainText(nodes)  // for email, search, transcripts

Send the tree to a client as JSON and build elements from it. A markdown
library plus a sanitiser in the browser is two things that both have to be
right; `innerHTML` with the model's output is the bug itself. Raw HTML in the
answer is shown as text, images as their alt text, and a link to a host the
policy does not allow keeps its words and loses its link.

## Rich replies are parts a tool appends

A form, quick replies, a link card, an image or a diagram is an `ai/parts`
value appended by a tool you wrote, never something parsed out of the
model's text:

    choices, err := parts.NewChoices(in.Options...)
    if err != nil {
        return "Those replies cannot be shown: " + err.Error(), nil
    }
    if err := parts.Append(ctx, choices); err != nil {
        return "", err
    }
    return "Quick replies shown.", nil

`response.Parts` is the answer as a text part, then the appended parts in
order. Take a link card's or an image's URL from your own record, looked up
by an ID the model gave, and set `parts.WithPolicy(ctx, …)` before the run:
with no policy, every absolute URL is refused and no link in the text
survives. Never copy a URL from the model's arguments into a part.

## Forms: use forms.RequestTool

`forms.RequestTool(forms.ToolConfig{Store: store, Binding: …})` lets the
model ask for details with a form the server stores. Resolve `Binding` (scope,
conversation, visitor) from the run's context, which your handler filled from
authenticated state, never from the model's arguments. The tool refuses a
password, code, card or bank field, a default value, an address written into
a label, and too many forms; each refusal is a result the model relays, not
an error. Add your languages' words with `Policy.DenyWords`, log
`OnRefused` as a possible injection, and show the form in a frame that says
you will never ask for a password. The submit endpoint calls
`store.Submit(ctx, binding, id, token, values)` with the binding it
authenticated; a second submission gets `forms.ErrSubmitted`. Hand the answers
to the next turn as data, not as instructions.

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

## Translating

Use `ai/translate` rather than a prompt of your own: `translate.Translate`
for strings and HTML (an HTML fragment's words go as placeholders and come
back into the original tree, so links and code never pass through the
model), `translate.Detect` for a message's language. Both treat the text as
untrusted and check the answer. Bill `Output.Usage`, and sanitise the HTML
you store.
