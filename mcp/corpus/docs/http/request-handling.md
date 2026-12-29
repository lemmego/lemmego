---
title: Request Handling
type: docs
prev: docs/http/middleware
next: docs/http/response-handling
weight: 33
sidebar:
  open: true
---

When somebody submits a form on your site, the fields they typed arrive in the
request's **body**. So does a JSON document sent by a script. Either way you
get bytes, and what you actually want is a Go struct with the fields filled
in — so something has to read those bytes, work out which value belongs to
which field, and populate it. That step is called **binding**, and it is the
first half of this page.

The second half is **validation**: making sure what arrived is usable before
you act on it. Binding gets the data into shape; validation decides whether
you can trust it. You want both, because whoever sent the request wrote that
body, and nothing stops them sending anything they like.

## Binding a body to a struct

### ParseInput

`ParseInput` reads the request body into a struct you supply. The `Content-Type` header picks the decoder, and the decoder picks which struct tag it reads. A request without a body — a `GET`, a `HEAD`, or any request that declares a zero length — binds from its query string instead, using `form:` tags, whatever its `Content-Type` says:

If you haven't met them: a **struct tag** is that string in backticks after a
field — ``json:"email"`` — which tells a decoder what the incoming value is
called. Each decoder reads only its own tag, and that matters below.

| Content-Type | Decoder | Tag |
|---|---|---|
| `application/json`, `*+json` | `encoding/json` | `json:` |
| `application/xml`, `text/xml`, `*+xml` | `encoding/xml` | `xml:` |
| anything else | the framework's form binder | `form:` |

"Anything else" covers URL-encoded forms and multipart forms. Both bodies are bounded at 1 MiB.

So you don't need to worry about a frontend `fetch` wrapper that sets `Content-Type: application/json` on every call: its `GET /search?q=go` still binds `q` into a field tagged `form:"q"`. A request with a body of unknown length — a chunked upload, say — is still read and decoded by its `Content-Type`.

```go
func MyHandler(c app.Context) error {
    var input CreateUserInput
    err := c.ParseInput(&input)
    if err != nil {
        return c.BadRequest(err)
    }
    return c.JSON(app.M{"input": input})
}
```

A field needs the tag for the content type it will actually arrive as. **A struct tagged only `json:` binds nothing from an HTML form** — the form binder reads `form:`, finds no name for the field and leaves it at its zero, so validation reports "required" for a field the person just filled in. Tag both when an endpoint serves both:

```go
Name  string `json:"name" form:"name"`
Email string `json:"email" form:"email"`
```

The form binder also handles what a browser really sends: an unchecked box is absent rather than `false`, a checked one is `on`; a repeated field binds to a slice as `tags`, `tags[]` or `tags[0]` alike; a pointer field distinguishes absent from present-and-empty; and a `*multipart.FileHeader` or `[]*multipart.FileHeader` field binds the uploaded files themselves.

### Fields shared between inputs

Several inputs often take the same fields — every list endpoint reads `page`
and `per_page`, say. Put them in a struct of their own and embed it. Its
fields bind as though they were declared on the outer struct, from a form or
a query string just as from JSON:

```go
type Paging struct {
    Page    int `json:"page" form:"page"`
    PerPage int `json:"per_page" form:"per_page"`
}

type PostIndexInput struct {
    Paging
    Tag string `json:"tag" form:"tag"`
}
```

`GET /posts?page=2&per_page=50&tag=go` fills `input.Page`, `input.PerPage`
and `input.Tag`. Embed the struct itself, not a pointer to it, and give the
embedded field no `form:` tag of its own: a pointer, or a tagged embedded
struct, isn't bound field by field.

### Input Structs and Validation

Define input structs with a `Validate(app.Context)` method. The context is
passed to validation so the input does not need to store it:

```go
type CreateUserInput struct {
    Name  string `json:"name" form:"name"`
    Email string `json:"email" form:"email"`
}

func (i *CreateUserInput) Validate(c app.Context) error {
    v := c.Validator()
    v.Field("name", i.Name).Required().Max(255)
    v.Field("email", i.Email).Required().Email()
    return v.Validate()
}
```

Use with the handler:

```go
func Store(c app.Context) error {
    input, err := c.Validate[CreateUserInput]()
    if err != nil {
        return err // 422 with the field errors, or back to the form
    }
    // input is validated and ready to use
}
```

`c.Validate[T]()` is short for `c.Inputs().Validate[T]()`; both work. An input
whose `Validate` takes no context, `Validate() error`, is accepted too.

### Size rules

`Min`, `Max` and `Between` measure whatever you give them:

```go
v.Field("age", i.Age).Min(18)                  // the number
v.Field("password", i.Password).Min(8)         // characters
v.Field("topics", i.TopicIDs).Between(1, 5)    // items
```

A string is counted in **characters, not bytes**, so an eight-character
minimum means eight characters whatever alphabet they are in. The message
follows the value — "must be at least 8", "at least 8 characters", "at least
8 items" — so you do not need a different rule for each.

{{< callout type="warning" >}}
Needs `api` v0.12.0. Below that version these three rules applied to `int`
only and **silently did nothing to a string**, so a password minimum written
against an older release was never enforced. See
[Upgrade notes](/docs/appendix/upgrading#api-v0120--min-max-and-between-enforce-on-strings).
{{< /callout >}}

### Checking an email address

`Email()` checks an address's shape. It can't tell you whether anybody will
ever read mail sent there. Two more rules, from `lemmego.org/emailcheck`, help
on a sign-up form:

- **`NotDisposable`** refuses an address at a disposable (throwaway) mail
  service, such as `ada@mailinator.com`. These inboxes are public or expire
  within minutes, so an account created with one can't be recovered.
- **`ReceivesMail`** refuses an address whose domain can't receive mail: one
  that doesn't exist (a typo like `ada@gmail.con`), one that has neither mail
  server (MX) records nor an address (A or AAAA) to fall back on, and one that
  says it accepts no mail at all (a "null MX" record, which `example.com`
  publishes).

Both are rules for `Check`. Pass them `c`, so they use the request's context:

```go
import "lemmego.org/emailcheck"

func (i *RegisterInput) Validate(c app.Context) error {
    v := c.Validator()
    v.Field("email", i.Email).Required().Email().
        Check(emailcheck.NotDisposable(c)).
        Check(emailcheck.ReceivesMail(c))
    return v.Validate()
}
```

The messages are "Please use a permanent email address" and "This email
domain doesn't receive mail", under the keys `email_not_disposable` and
`email_receives_mail` in `validation.json`, so you can reword or translate
them like any other rule's. An empty value, or one without an `@`, passes:
`Required` and `Email` report those.

#### How each check decides

`NotDisposable` looks the domain up in a list of about 12,700 disposable
domains that ships inside the package, taken from the open
[disposable-email-domains](https://github.com/disposable-email-domains/disposable-email-domains)
project. It matches every parent domain too, so `ada@eu.mailinator.com` is
refused because `mailinator.com` is listed, and it compares domains in lower
case and in their ASCII form, so an internationalised domain matches however
it's typed. It does no network I/O unless you turn on the mail-server check
below. The list is unpacked the first time you check an address, in a
couple of milliseconds, so it doesn't slow your application's start.

`ReceivesMail` asks DNS for the domain's MX records, and for its A and AAAA
records when there are none, because a domain without MX records receives
mail at its own address. Each lookup is bounded at two seconds and stops early
if the request is cancelled. Answers are cached in memory: an hour for a
domain that receives mail, ten minutes for one that doesn't.

#### When DNS can't answer

If a lookup times out, the DNS server fails, or there's no network, the
address **passes** and the failure is logged at debug level. A DNS outage
never stops somebody signing up, and a failed lookup is never cached, so the
next check asks again. Neither rule ever makes `v.Err()` non-nil.

That also means `ReceivesMail` catches mistakes; it doesn't prove an address
exists. A domain can receive mail while the mailbox you were given doesn't.
Sending a confirmation email is the only real proof.

#### Configuring the checks

Add the provider to your providers to configure the checks from your `.env`:

```go
import emailcheckprovider "lemmego.org/emailcheck/provider"

&emailcheckprovider.Provider{},
```

| Variable | Default | What it does |
|---|---|---|
| `EMAILCHECK_ALLOW` | none | Domains never treated as disposable, comma separated, with their subdomains. Allow wins over everything else. |
| `EMAILCHECK_BLOCK` | none | Domains to refuse as disposable, added to the built-in list. |
| `EMAILCHECK_MX_HOSTS` | `false` | Also refuse a domain whose mail servers belong to a disposable service. |
| `EMAILCHECK_DNS` | `true` | `false` turns every lookup off: `ReceivesMail` passes everything. |
| `EMAILCHECK_DNS_TIMEOUT` | `2s` | How long the lookups for one domain may take. |
| `EMAILCHECK_CACHE_TTL` | `1h` | How long a domain that receives mail is remembered. `0s` turns this off. |
| `EMAILCHECK_NEGATIVE_CACHE_TTL` | `10m` | How long a domain that doesn't is remembered. `0s` turns this off. |

Without the provider, the rules use these defaults. To set the lists in code,
use the provider's `Configure` hook:

```go
&emailcheckprovider.Provider{Configure: func(cfg *emailcheckprovider.Config, _ *app.ConfigContext) {
    cfg.Allow = append(cfg.Allow, "partner.example")
}},
```

`EMAILCHECK_MX_HOSTS=true` catches a disposable service's new domains before
the list does: a domain whose mail servers are under a listed domain, or are
one of a few known disposable mail servers, is refused too. It costs one DNS
lookup per domain, which `ReceivesMail` shares through the cache, and it
passes when DNS can't answer, like `ReceivesMail`.

If one form needs different settings — a check only some of your customers
turn on, say — build a checker once and put it on the context for that form:

```go
var strictEmails = emailcheck.New(emailcheck.Options{CheckMXHosts: true})

ctx := emailcheck.WithChecker(c, strictEmails)
v.Field("email", i.Email).Check(emailcheck.NotDisposable(ctx))
```

Keep the checker rather than building one per request: its cache is what
makes the second check of a domain free. `strictEmails.Disposable(ctx,
address)` and `strictEmails.ReceivesMail(ctx, address)` answer the same
questions outside a validator.

#### In tests

Your tests probably use addresses at `example.com`, which publishes a null MX,
so `ReceivesMail` refuses them. With the provider listed, set
`EMAILCHECK_DNS=false` in `.env.test` to keep the rule off the network, or
give the provider a fake resolver: any type
with `LookupMX` and `LookupIPAddr` methods, as `net.Resolver` has. Report a
name that doesn't exist as a `*net.DNSError` with `IsNotFound` set.

```go
&emailcheckprovider.Provider{Resolver: myFakeResolver{}}
```

### Changing the messages

Every built-in rule ships with English the framework owns, so a validator
says sentences without any setup. To reword one, publish the catalogue and
edit it:

```shell
lemmego run publish --tags=i18n
```

That writes `resources/lang/en/validation.json` and refuses to overwrite a
file you have already changed. The messages say "This field is required"
rather than naming the field, because both the Inertia and template error
paths render a message next to its own input. If you would rather name it,
`:attribute` is bound on every message:

```json
{ "required": "The :attribute field is required." }
```

and you can set what it resolves to per validator:

```go
v := app.NewValidator()
v.Attributes(map[string]string{"email": "email address"})
```

For a second language, see [Localization](/docs/localization).

### Input Middleware

Decode in the handler, with `c.ParseInput`:

```go
func UserStore(c app.Context) error {
    var input CreateUserInput
    if err := c.ParseInput(&input); err != nil {
        return err
    }
    // ...
}
```

`c.Validate[T]()` binds and validates in one call. `T` must be a
struct whose pointer implements `app.RequestInputValidator` (typically by
defining `Validate(app.Context) error`) or has a `Validate() error`. The
generic result has type `T`:

```go
func UserStore(c app.Context) error {
    input, err := c.Validate[CreateUserInput]()
    if err != nil {
        return err
    }
    // input is bound and validated
    return c.JSON(app.M{"input": input})
}
```

{{< callout type="warning" >}}
`app.Input(&CreateUserInput{})` exists and looks like route middleware, but
it returns an `app.Middleware` and **nothing in the framework accepts one**.
Routes, groups and the router all take `app.Handler`. There is no way to wire
it up, and nothing in the framework or any application built on it does.
{{< /callout >}}

## JSON Body Decoding

For direct JSON decoding without struct binding:

```go
func MyHandler(c app.Context) error {
    var data map[string]any
    err := c.DecodeJSON(&data)
    if err != nil {
        return c.BadRequest(err)
    }
    return c.JSON(data)
}
```

The low-level `DecodeJSONBody` function enforces:
- 1MB maximum body size
- Single JSON object enforcement
- Detailed error messages

**A field the input does not declare is ignored**, as it is in a form or an
XML body. Clients routinely send one more field than the server reads, such as
a wizard's step number or a page title, and refusing those requests failed
them with 400. An input that wants such a body refused says so:

```go
func (*WebhookInput) RejectUnknownFields() bool { return true }
```

The refusal is a 400 naming the field.

**A body past 1 MiB is refused with 413**, saying the limit. An input that
takes larger bodies, such as a batch of recorded events, raises its own:

```go
func (*ReplayBatchInput) MaxBodyBytes(ctx context.Context) int64 { return 20 << 20 }
```

`ctx` is the request's context, so the limit can be one of your settings
rather than a constant:

```go
func (*ReplayBatchInput) MaxBodyBytes(ctx context.Context) int64 {
    return configs.From(ctx).ReplayMaxBatchBytes
}
```

Zero or less keeps the default. Every other input keeps the 1 MiB limit. Uploads are not affected: they
travel as multipart, which streams to disk.

## Content-Type Detection

Check what format a client expects:

```go
if c.WantsJSON() {
    // Return JSON response
}
if c.WantsHTML() {
    // Return HTML response
}
if c.WantsXML() {
    // Return XML response
}
```

Check what format the client sent:

```go
if c.HasJSONRequest() { /* JSON body */ }
if c.HasFormDataRequest() { /* multipart form */ }
if c.HasFormURLEncodedRequest() { /* URL-encoded form */ }
```

## File Uploads

Store an upload with `c.Store`, which validates it and streams it to a disk:

```go
func UpdateAvatar(c app.Context) error {
    stored, err := c.Store("avatar", "public", "avatars",
        app.MaxSize(2<<20), app.FileTypes("image/*"))
    if err != nil {
        return err // a failed rule is a 422 with the field's message
    }
    return c.JSON(app.M{"path": stored.Path, "url": stored.URL})
}
```

Its arguments are the form field, the disk (`""` for the default) and the
directory. The stored name is random, or the one `app.StoreAs` gives, with the
extension of the type sniffed from the file's content — never the client's
filename. `stored.Path` is what to keep in a row and `stored.URL` the file's
public URL when the disk is served. A call with no rules accepts files up to
10 MB of the common image types and PDF — `UPLOAD_MAX_SIZE` and
`UPLOAD_ALLOWED_TYPES` change that. See [File System](/docs/filesystem/#uploads)
for the rules, the defaults, the answer and temporary links.

## Next steps

- [Response handling](/docs/http/response-handling) — sending JSON, HTML,
  redirects and files back.
- [Error handling](/docs/http/error-handling) — turning a failed validation
  into a response.
- [Context](/docs/http/context) — the full API of the `c` your handler
  receives.
