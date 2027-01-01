---
title: Rich replies and forms
type: docs
prev: docs/ai/tools
next: docs/ai/translating
weight: 140
sidebar:
  open: true
---

A chat answer is often more than prose: a short form asking for an order
number, a row of quick-reply buttons, a card linking to a help article, a
diagram. Anything a model writes can be steered by text it read — a customer's
post, a web page — so none of that can come from the model's own output. If a
reply could carry HTML the model wrote, a planted "verify your account: enter
your password" would reach your customer's screen as a real-looking form.

Lemmego gives you three packages for this:

- `lemmego.org/ai/safetext` turns the model's markdown into a tree of plain
  nodes your page renders without ever parsing HTML.
- `lemmego.org/ai/parts` is the closed set of things a reply can show besides
  prose. A **part** is a small typed value — a form, quick replies, a link
  card, an image, a diagram — that one of *your* tools appends while the model
  runs. The model asks; your code decides what is shown.
- `lemmego.org/ai/forms` stores forms your server built, accepts each one's
  answers once, from the conversation it was raised in, and keeps the answers
  encrypted.

All three ship in `lemmego.org`; there is nothing extra to install.

## Render the model's text

Pass the answer to `safetext.Parse` and render the tree it returns, never the
string:

```go
import "lemmego.org/ai/safetext"

policy := safetext.LinkPolicy{AllowHost: safetext.Hosts("help.acme.com", "*.acme.com")}
nodes := safetext.Parse(response.Content, policy)

page := safetext.HTML(nodes)       // for a page rendered on the server
text := safetext.PlainText(nodes)  // for an email, a search index, a transcript
```

`Parse` reads a small subset of markdown: paragraphs, **bold**, *italic*,
`inline code`, code blocks, ordered and unordered lists, links, line breaks,
block quotes, and headings — `#` and `##` become level three, so an answer
never outranks the page it sits on. Everything else becomes text:

- raw HTML shows as the characters it was written with, so `<script>` is
  visible and inert;
- an image shows as its alt text;
- a link the policy refuses keeps its words and loses its link.

The nodes marshal to JSON (`{"type":"paragraph","children":[…]}`), which is
what you send to a browser or a widget. Build elements from them — a
paragraph becomes a `<p>`, a text node a text node — and never assign
anything to `innerHTML`. You need no markdown library and no sanitiser on the
client, because nothing there has to decide what is safe.

`safetext.HTML` escapes every text node, emits only the tags the node kinds
map to, and gives each link `rel="noopener noreferrer nofollow"` and
`target="_blank"`. It checks each link again as it renders, so a tree you
read back from storage cannot carry a `javascript:` link through.

### The link policy

A link stays a link only when it is an absolute `http`, `https` or `mailto`
URL, carries no user name or password (`https://bank.example@evil.example` is
refused), and, when you set `AllowHost`, names a host it allows — for
`mailto`, the address's domain. `safetext.Hosts` builds an allow-list: exact
hosts, and `*.acme.com` for its subdomains.

The zero `safetext.LinkPolicy` keeps any http, https or mailto link. In a
reply, though, the policy comes from `parts.Policy` (below), and there the
default is stricter.

{{< callout type="warning" >}}
**With no `parts.Policy` in the context, every link in a reply's text is
dropped.** The words stay; the links go. Set a policy listing your own hosts
before the run if you want links to survive.
{{< /callout >}}

## Reply parts

Each part is a plain struct whose JSON names its type and version:

```json
{"type":"choices","v":1,"options":["Billing","Something else"]}
```

| Type | What it shows | Built from |
|---|---|---|
| `text` | the model's answer, as markdown and its safetext nodes | the run, automatically |
| `form` | a form stored by `ai/forms` | `forms.RequestTool`, or `Form.Part` |
| `choices` | up to 6 quick-reply buttons, labels only (60 characters each) | `parts.NewChoices` |
| `link_card` | a title, a description and a URL | a record you looked up by ID |
| `image` | a media item you own, with alt text | your media library |
| `diagram` | mermaid source for the browser to draw | `parts.NewDiagram` |

Every string is capped and stripped of control characters and the
bidirectional overrides that make text read differently from what it says.
`parts.Unmarshal` refuses a type, version or key it does not define, so a
stored row or a client cannot slip in a part your server never made.

### Append a part from a tool

A tool appends parts with `parts.Append` and the context it was given. The
model only reads the tool's result text, so it never sees a part and has
nothing to forge:

```go
type suggestInput struct {
    Options []string `json:"options"`
}

suggest, err := ai.NewTool("suggest_replies", "Offer the person a few quick replies",
    json.RawMessage(`{"type":"object","properties":{"options":{"type":"array","items":{"type":"string"}}},"required":["options"]}`),
    func(suggestInput) error { return nil },
    func(ctx context.Context, in suggestInput) (string, error) {
        choices, err := parts.NewChoices(in.Options...)
        if err != nil {
            return "Those replies cannot be shown: " + err.Error(), nil
        }
        if err := parts.Append(ctx, choices); err != nil {
            return "", err
        }
        return "Quick replies shown.", nil
    })
```

`Client.Run`, `Stream` and `Resume` collect what their tools append. The
reply's parts are on the response: first a text part holding the answer,
already rendered under the policy, then each appended part in order:

```go
ctx = parts.WithPolicy(ctx, parts.Policy{AllowHost: safetext.Hosts("help.acme.com")})

response, err := client.Run(ctx, request, 6)
if err != nil {
    return err
}
body, err := json.Marshal(response.Parts) // [{"type":"text",…},{"type":"choices",…}]
```

A reply that asked for structured `Output` gets no text part. Keep
`response.Content` too: it is the plain-text fallback for surfaces that show
no parts, and `parts.PlainText(response.Parts)` writes the whole reply as text.

### Links, cards and images

Build a link card from a record you looked up by an ID the model gave, never
from a URL the model wrote. The same `parts.Policy` that keeps links in the
text decides which hosts a card's URL, or an image's absolute `src`, may
name. With no policy, `parts.Append` refuses them with `parts.ErrHost`, so a
tool that passed a model's URL through fails at once instead of in
production. An image `src` that is a path on your own host (`/media/42`)
needs no policy. If every URL your parts carry is one you built, allow every
host explicitly with `parts.Policy{AllowHost: parts.AnyHost}`.

### Diagrams

`parts.NewDiagram(source, alt)` accepts mermaid source of one of the types in
`parts.DiagramKinds` (flowchart, sequence, state, class, entity-relationship,
journey, timeline, pie, gantt), up to 5,000 characters. It refuses what would
change how mermaid runs or make the picture act: `%%{init}` directives, front
matter, `click`, `link` and `href` bindings, `call`, `javascript:` and HTML
tags. The error says what was refused, so return it to the model as the
tool's result. Draw the diagram in the browser with mermaid's strictest
security level, and show the source as text if drawing fails.

## Forms

A form here is a row your server created. The model can ask for one; it can
never draw one, fill one in, or read the answers back except as data you
hand it.

### Create the table

The table belongs to your application. Create it in a migration:

```go
var _ = migration.Add("20270101000000_create_ai_forms",
    migration.SQLFor(forms.SchemaStatements),
    migration.SQL("DROP TABLE ai_forms"),
)
```

It works on MySQL and MariaDB, Postgres and SQLite.
`forms.SchemaStatementsFor(dialect, "support_forms")` creates it under
another name; pass the same name to the store with `forms.WithTable`.

### Give the agent the tool

Open a store, then build the tool. `Binding` tells the tool which tenant,
conversation and visitor a form belongs to. Resolve it from the run's context,
which your handler filled from what it authenticated — never from the model's
arguments:

```go
store, err := forms.New(conn, forms.WithLimits(forms.Limits{MaxPending: 1, MaxPerHour: 3}))
if err != nil {
    return err
}

requestInfo, err := forms.RequestTool(forms.ToolConfig{
    Store: store,
    Binding: func(ctx context.Context) (forms.Binding, error) {
        chat, ok := chatFrom(ctx) // your own, set by the handler
        if !ok {
            return forms.Binding{}, errors.New("no conversation")
        }
        return forms.Binding{Scope: chat.TenantID, Bind: chat.ID, Visitor: chat.VisitorToken}, nil
    },
    OnRefused: func(ctx context.Context, schema forms.Schema, err error) {
        slog.WarnContext(ctx, "the agent asked for a form it may not show", "error", err)
    },
})
```

`forms.New` uses your application's `APP_KEY` to encrypt answers; pass
`forms.WithEncrypter` to use another key.

The model calls `request_info` with a purpose and up to six fields. The tool
checks them, stores the form, and appends a `form` part — carrying the
form's ID, its fields and a one-time submit token — to the reply. The model
is told the form's ID and field keys and to wait for the answer; it never sees
the token.

When the tool refuses a form, the model reads why ("this form asks for
something that is never asked for here") and tells the person. The run
carries on. `OnRefused` hears every refusal; a denied label is worth logging
as a possible prompt injection.

### What a form can ask for

Field kinds are a fixed set: `text` (up to 200 characters), `textarea`
(2,000), `email`, `phone`, `url` (https only, 500), `number` (with optional
`min` and `max`), `date` (with optional `earliest` and `latest`), `select`
and `radio` (up to 12 options of 60 characters), and `checkbox` (one
yes-or-no, such as consent). A form has 1 to 6 fields and a purpose of up to
200 characters, which your page shows as "why we're asking".

There is no password, secret, card, file or hidden kind, and no field can
have a default value. A label, option, title or purpose that writes in an
email address or a link is refused too, because a form asks: it never tells
the person what to answer.

`forms.DefaultDenyWords` always applies. It covers passwords and passcodes,
PINs, one-time and verification codes, 2FA, card numbers and CVVs, bank and
routing numbers, IBAN, social security and passport numbers, seed and recovery
phrases, private, secret and API keys, and a login together with a password,
code, PIN or OTP. It matches whatever the spacing, case, accents or letters
used (`p a s s w o r d`, `P4ssw0rd`, a fullwidth or Cyrillic look-alike).
"Login email" is fine; "login code" is not. Add to it:

```go
policy := forms.Policy{
    DenyWords: []string{"contraseña", "mot de passe"}, // your other languages
    DenyLabel: func(key, label string) bool {          // what words cannot say
        return strings.Contains(strings.ToLower(label), "maiden")
    },
}
store = store.With(policy) // one policy per tenant, sharing the connection
```

To let the model ask only for fields you defined, set `Policy.Catalogue`. A
requested field must then name a catalogue key, and its kind, label and
options come from your catalogue, not from the model.

### Accept the answers

Your submit endpoint receives the form ID, the token from the part and the
values. Call `Submit` with the binding *your* code authenticated:

```go
submission, err := store.Submit(ctx, forms.Binding{Scope: tenantID, Bind: conversationID, Visitor: visitorToken},
    input.FormID, input.Token, input.Values) // Values is a json.RawMessage
switch {
case errors.Is(err, forms.ErrAnswers):
    return c.SetStatus(http.StatusUnprocessableEntity).JSON(app.M{"error": err.Error()})
case errors.Is(err, forms.ErrSubmitted), errors.Is(err, forms.ErrExpired), errors.Is(err, forms.ErrCancelled):
    return c.SetStatus(http.StatusConflict).JSON(app.M{"error": err.Error()})
case err != nil: // ErrNotFound, ErrBinding, ErrToken: say the same thing for all three
    return c.SetStatus(http.StatusNotFound).JSON(app.M{"error": "form not found"})
}
```

`Submit` checks the form exists in the scope, then the conversation and
visitor, then the token, then that it is still pending and unexpired. It reads
the values strictly against the stored form: an unknown key, a key given
twice, the wrong kind of value, a value too long, an option the form does not
list, or a required field left empty is refused with a `*forms.Error` naming
the field. Then it records the answers with a single conditional update, so a
form is answered once: of two submissions racing, one wins and the other gets
`forms.ErrSubmitted`.

`submission.Answers()` lists the fields in the form's order with their labels
and values. Hand them to the agent's next turn as data, not as instructions
— for example inside a tagged block your instructions describe as the
customer's answers.

### Read and clean up

- `store.Get(ctx, scope, id)` reads a form for display, without answers. A
  pending form past its expiry reads as expired straight away.
- `store.Answers(ctx, scope, id)` decrypts a submitted form's answers. It does
  not check the visitor: call it only for readers you have authorised, such as
  a teammate's inbox.
- `store.Cancel(ctx, scope, id)` withdraws a pending form.
- `store.Expire(ctx)` marks pending forms past their expiry as expired; run it
  on a schedule if your own queries read the status column.
- `store.Prune(ctx, cutoff)` deletes finished forms — submitted, cancelled or
  expired — created before the cutoff. A form still open is never pruned.

## Behaviour and limits

- **Limits.** By default a conversation may hold one unanswered form and be
  sent three forms an hour; a form stays open 30 minutes, and you can set up
  to 24 hours. Change them with `forms.Limits`; a negative value turns a limit
  off. The limit is a result the model relays, not an error.
- **Storage.** Only a SHA-256 of the token and of the visitor is stored. The
  answers are AES-GCM ciphertext sealed to their form, so a ciphertext copied
  onto another row does not read as its answers. On MySQL the scope and
  conversation compare as bytes, so `Acme` and `acme` are different.
- **Other agents.** A subagent's run collects its own parts; they do not reach
  the parent's reply.
- **Parts per reply.** A reply holds at most 16 parts, its text part
  included; `parts.Append` returns `parts.ErrTooMany` past that.

## Security notes

- Never render the model's text as HTML. Send safetext nodes and build
  elements from them; on the server, use `safetext.HTML`.
- Render rich content only from `parts` your server assembled. Never parse a
  form, a card or a diagram out of a message's text.
- Never take a URL from the model. Resolve links and images from your own
  records by ID, and list your hosts in `parts.Policy`.
- Show every form in a frame the text cannot imitate — your logo and name,
  "why we're asking", and a line saying you will never ask for a password or a
  card number there.
- Rate-limit your submit endpoint, and set `autocomplete="off"` on fields
  other than name, email and phone so a browser does not offer saved
  credentials.
- Mask the form in any session-replay recording, and remember that scripts on
  the page hosting a widget can read what is typed into it. That is why the
  sensitive kinds do not exist at all.

## Next steps

- [Tools](/docs/ai/tools) — how tools are built, validated and approved.
- [Agents](/docs/ai/agents) — give a named assistant these tools.
- [Migrations](/docs/migrations) — running the migration that creates the
  forms table.
