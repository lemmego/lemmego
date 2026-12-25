# lemmego/mail

Transactional email for Lemmego applications: a mailable describes the
message, a renderer builds both bodies, a transport sends it, and `tasker`
takes it off the request.

```go
import "lemmego.org/mail"

type Welcome struct{ User *models.User }

func (w Welcome) Build(ctx mail.Context, r mail.Renderer) (*mail.Message, error) {
    html, text, err := r.Render("welcome", w)
    if err != nil {
        return nil, err
    }
    return &mail.Message{
        To:      []mail.Address{{Name: w.User.Name, Email: w.User.Email}},
        Subject: "Welcome to Acme",
        HTML:    html,
        Text:    text,
    }, nil
}

// in a handler
return mail.Queue(c.RequestContext(), Welcome{User: user})
```

## Install

```bash
go get lemmego.org/mail
```

```go
import (
    "lemmego.org/mail"
    _ "lemmego.org/mail/transports" // registers smtp, mailgun, postmark, resend, brevo
)

&mail.Provider{}
```

The provider reads `mail.Config` from `MAIL_*` once, in the configure phase,
and builds the transport `MAIL_MAILER` names:

| `MAIL_MAILER` | Reads |
|---|---|
| `log` — the default, unless `MAIL_HOST` is set | — |
| `smtp` — the default when `MAIL_HOST` is set | `MAIL_HOST`, `MAIL_PORT`, `MAIL_USERNAME`, `MAIL_PASSWORD`, `MAIL_ENCRYPTION`, `MAIL_EHLO_DOMAIN`, `MAIL_TIMEOUT` |
| `mailgun` | `MAILGUN_DOMAIN`, `MAILGUN_SECRET`, `MAILGUN_ENDPOINT` |
| `postmark` | `POSTMARK_TOKEN`, `POSTMARK_MESSAGE_STREAM` |
| `resend` | `RESEND_KEY` |
| `brevo` | `BREVO_API_KEY` |

`MAIL_FROM_ADDRESS` and `MAIL_FROM_NAME` (falling back to `APP_NAME`) are the
default sender, `MAIL_TEMPLATES` the template directory and `MAIL_LOG_BODIES`
whether the log transport writes bodies. A transport is available once its
package is imported — `mail/transports` imports all five — and
`mail.RegisterTransport(name, factory)` adds your own. A `MAIL_MAILER` nobody
registered stops the boot with every other configuration problem.

**With `MAIL_MAILER` unset and no `MAIL_HOST`, mail is written to the log
rather than sent.** That default is deliberate: the alternative is a framework
that emails real people from somebody's laptop the first time a test fixture
is seeded. It warns in production so the default cannot be the reason nothing
arrives.

Decide something in code with a `Configure` hook, which runs after the
environment is read:

```go
&mail.Provider{Configure: func(cfg *mail.Config, c *app.ConfigContext) {
    cfg.From = mail.Address{Name: "Acme", Email: "hello@example.com"}
}}
```

`Provider.Transport` replaces the configured transport outright — a test
passes `mailtest.Recorder` — and `Provider.Renderer` the template renderer.

## `Send` on the request, `Queue` off it

```go
mail.Send(ctx, mailable)    // delivers on the calling goroutine
mail.Queue(ctx, mailable)   // hands it to tasker
```

Both use the mailer of the application `ctx` belongs to — pass the context you
were given, not `context.Background()`. `mail.From(ctx)` returns that
`*mail.Mailer`.

**Prefer `Queue` for anything triggered by a request.** An SMTP conversation
is several round trips to someone else's server, and a relay having a slow
minute should not become a slow minute for the person who just signed up.

`Queue` needs `lemmego/queue` registered and a worker running. The provider
registers the job on **every** process, worker included — a worker needs the
factory to rebuild the job, and the same provider list boots both.

`Queue` takes `tasker.DispatchOpt`, so a digest can be deferred or put on its
own queue:

```go
mail.Queue(ctx, digest, tasker.WithDelay(10*time.Minute))
mail.Queue(ctx, digest, tasker.OnQueue("mail"))
```

## Three interfaces

```go
type Mailable interface {
    Build(ctx Context, r Renderer) (*Message, error)
}

type Renderer interface {
    Render(name string, data any) (html, text string, err error)
}

type Transport interface {
    Send(ctx Context, m *Message) error
}
```

A **mailable** describes the message once, in one place, so the subject and
the template are not scattered across handlers.

The renderer is **passed into `Build`** rather than resolved from a container.
That is what makes a mailable a plain value you can construct and assert on in
a test without booting an application.

## Templates

```
resources/mail/
  welcome.gohtml     # the HTML body
  welcome.gotxt      # optional: a hand-written text part
  fr/welcome.gohtml  # optional: a translation, per template
```

```go
mail.NewRenderer("resources/mail")        // from disk; the default
mail.FSRenderer(embedded, "mail")         // from an embed.FS
```

Override the directory with `MAIL_TEMPLATES`, or `cfg.Templates` in a
`Configure` hook.

**A plain-text alternative is generated from the HTML** when there is no
`.gotxt` beside it, via `mail.TextFromHTML`. Both renderers — disk and
`embed.FS` — honour a `.gotxt`, and both fall back per template, so a
translated HTML body keeps the base language's hand-written text part rather
than dropping to a derived one. It keeps link targets — a text part
reading "click here" with no URL is worse than no text part — and collapses
whitespace, which HTML has plenty of and a text email should not.

## Recipients, attachments and inline images

```go
m := &mail.Message{
    To:      []mail.Address{{Email: customer.Email}},
    Cc:      []mail.Address{{Email: "accounts@example.com"}},
    Bcc:     []mail.Address{{Email: "audit@example.com"}},
    Subject: "Your invoice",
    HTML:    html,
}
m.Attach("invoice.pdf", pdf)          // a download
err := m.AttachFile("terms.pdf")      // read now, attached under its base name
src := m.Embed("logo.png", logo)      // "cid:logo.png", for <img src="…">
```

**Bcc recipients are on the envelope only.** No header names them, so one
reader cannot learn who else received the message. A message with only Bcc
recipients is valid and goes out addressed to `undisclosed-recipients:;`.
Each mailbox is sent to once, however many of To, Cc and Bcc name it.

An **inline** attachment is part of the HTML body rather than a download —
that is how a logo survives a client that blocks remote images, which is most
of them. Its content id is its filename, so a template can name it before the
message exists: `<img src="cid:logo.png">`.

Attachments travel **inside the queued job's payload**, because a worker may
not share the web process's disk. That is fine for an invoice; for anything
large, send it with `Send` rather than `Queue`, or link to the file.

The message is encoded once, in `mail`, by `Message.Encode` and
`Message.WriteTo` — a second transport is a delivery mechanism and nothing
else. The structure is the smallest that holds the message:
`multipart/alternative` for two bodies, `related` around that for inline
images, `mixed` around that for attachments.

## Message-ID

Every message the mailer builds gets a `Message-ID`, assigned **on the process
that built it** — so a queued message's id is known the moment `Queue`
returns, and is the same on every retry. It is the key a provider's bounce or
complaint webhook names, and SMTP never hands a client the relay's own queue
id. To keep it beside the record it concerns, build first:

```go
message, err := mailer.Prepare(ctx, Invoice{Order: order})
if err != nil {
    return err
}
order.MessageID = message.MessageID     // match a bounce back to the order
return mailer.QueueMessage(ctx, message)
```

Set `Message.MessageID` yourself to choose it.

## Permanent and temporary failures

A queued message that fails **permanently** is failed at once instead of
retried. Retrying a mailbox that does not exist is not harmless: every attempt
is another refusal recorded against the sender, which is what a reputation
system is built to notice.

| Failure | Permanent? |
|---|---|
| The message is invalid (any `Validate` error) | Yes |
| A 5xx reply to a recipient, to `DATA`, or to the message body | Yes |
| A 4xx reply anywhere — greylisting, a full mailbox, a busy relay | No |
| A 5xx reply to `AUTH` or `MAIL FROM` | No: that is this account's configuration, and once it is fixed the queued mail should still go out |
| A dropped connection, a timeout | No |
| `ErrNoMailer` on a worker | No: a deployment to fix |

`mail.IsPermanent(err)` answers the same question for your own code, and a
custom transport marks a failure with `mail.Permanent(err)`.

**A refused recipient sends to nobody.** The message is aborted before `DATA`
rather than delivered to the others, because a partial delivery reported as a
failure would be retried and everyone who got it would get it again. The
error is a `*smtp.RejectedError` naming every refused recipient, and it is
permanent only when every refusal is — one greylisted mailbox among them may
yet take the whole message on a retry:

```go
var rejected *smtp.RejectedError
if errors.As(err, &rejected) {
    for _, r := range rejected.Rejections {
        // r.Recipient, r.Err.Code, r.Err.Msg
    }
}
```

Once the relay has accepted the message, a failed `QUIT` is not reported: the
message is delivered, and reporting it would have a queue deliver it twice.

## A message is validated before a transport is dialled

```go
func (m *Message) Validate() error
```

| Refused | Why |
|---|---|
| No recipient | Nothing to send to |
| No subject | A blank subject line is always a bug |
| **Neither body** | An empty message is always a bug, and a relay that accepts it has published the bug to a real person |
| Invalid recipient address | To, Cc, Bcc or Reply-To — caught here rather than mid-conversation |
| No sender anywhere, or an invalid one | Not the mailable's, not the mailer's default |
| A header with a line break in its value | **Header injection**: a value from a request could otherwise start a `Bcc:` of the attacker's choosing |
| A header the message writes itself (`From`, `To`, `Subject`, `Message-ID`, the MIME headers…) | Set the field instead; two `From` headers is how a message fails DMARC |
| An attachment with no filename, an unreadable content type, or a content id used twice | |

Validating first means a bug surfaces as an error in your logs rather than as
a connection to a relay that then rejects it, or worse, accepts it.

Non-ASCII headers are RFC 2047 encoded, so a subject with an em dash or a
name with an accent arrives readable rather than as mojibake.

## SMTP configuration

```go
smtp.Config{
    Host:       "smtp.example.com",
    Port:       587,          // default
    Username:   "…",
    Password:   "…",
    Encryption: "starttls",   // "tls" (465, 2465), "starttls" (587, 2587), "none"
    Timeout:    30 * time.Second,
}
```

`Encryption` is inferred from the port when unset: `tls` for 465 and 2465,
`starttls` otherwise. The alternates matter more than they look: a cloud
platform that blocks outbound SMTP to stop its customers sending spam blocks
25, 465 and 587, so 2465 and 2587 are what every relay publishes for people
deploying there — and therefore exactly what somebody reaches for after a dial
to 465 times out. Guessing STARTTLS for 2465 is the bad failure, because the
server is waiting for a TLS ClientHello and gets a plaintext EHLO: there is no
clean refusal to read, it hangs until something times out, which looks
identical to the blocked port that sent you there.

`Timeout` bounds the whole conversation, because a relay having a slow minute
must not hold a worker indefinitely.

`LocalName` is the name given in `EHLO`. Unset, it is net/smtp's `localhost`,
which some relays and most spam filters score against — a server introducing
itself as localhost from a public address is either misconfigured or lying.

### Authentication

With a `Username`, the transport picks from what the relay advertises: `PLAIN`,
then `LOGIN`, then `CRAM-MD5`. `LOGIN` matters more than it looks: Microsoft
365's relay offers it and not `PLAIN`, so without it a password that works in
every mail client is refused. A relay that offers none of them, or no `AUTH`
at all, is an error that says so rather than a refusal mid-conversation.

`Config.Auth` overrides the choice, and is how a mailbox that no longer
accepts a password is reached:

```go
smtp.Config{
    Host: "smtp.gmail.com",
    Auth: smtp.XOAuth2("me@example.com", func() (string, error) {
        t, err := tokenSource.Token() // called per connection: tokens expire
        if err != nil {
            return "", err
        }
        return t.AccessToken, nil
    }),
}
```

`smtp.LoginAuth` is exported for choosing `LOGIN` explicitly. Like net/smtp's
`PlainAuth`, both refuse to send a credential over a connection that is
neither encrypted nor to localhost.

`InsecureSkipVerify` exists for a local relay with a self-signed certificate
and for nothing else. Against a real relay it makes the TLS pointless, since
an interceptor can present any certificate and read every message.

## Testing

`mailtest.Fake(a)` makes an apptest App's mailer record every message, by the
Mailable it was built from and the message it became, until the test ends —
through `Mailer.Intercept`, so `mail.Send`, `mail.Queue` and a held
`*mail.Mailer` all reach it:

```go
mails := mailtest.Fake(a)
a.Post("/register").JSON(in).Send().AssertStatus(201)
mails.AssertSent[*mailables.Welcome](func(m *mailables.Welcome) bool { return m.Name == "Ada" })
mails.AssertQueued[*mailables.Receipt]()
msg := mails.AssertSentTo("ada@example.com") // Subject, HTML, Text, Attachments
mails.AssertNotSent[*mailables.PasswordReset]()
mails.AssertCount(2)
```

For checks at the transport level, `Recorder` is a transport that records:

```go
import "lemmego.org/mail/mailtest"

recorder := mailtest.NewRecorder()
a := apptest.New(t, apptest.WithProviders(&mail.Provider{Transport: recorder}))

// …trigger the thing that sends…

if recorder.Count() != 1 {
    t.Fatalf("expected one message, got %d", recorder.Count())
}
if got := recorder.To("grace@example.com"); len(got) != 1 {
    t.Fatal("nothing went to grace")
}
```

`Recorder` is safe for concurrent sends, which matters the moment a test
exercises a worker. `Messages`, `Count`, `Last`, `To`, `For` and `Reset` are
the whole surface. `To` matches the To header only; `For` matches every
mailbox the message was delivered to, Cc and Bcc included.

`mail.NewLogTransport()` is the other half: it writes the message to the log,
and is what you get by default.

Outside production it logs the **rendered bodies** too, because there the log
is the only inbox there is — a verification email whose link is never printed
looks like a broken feature rather than an unconfigured transport. In
production it records the envelope only: those links are working credentials,
and a log is read by more people and kept far longer than an inbox. Note that
in production this transport should not be in use at all, and the provider
warns when it is.

`MAIL_LOG_BODIES` overrides the decision in either direction. An absent or
empty value means the default; anything unreadable means the default plus a
warning, because a typo here decides whether a credential is written to a log.

```shell
MAIL_LOG_BODIES=false   # a staging box that must not log credentials
```

Mail is queued, so it is the **worker** that writes these records, not the web
process. If nothing appears after a sign-up, check that a worker is running
before suspecting the mailer.

## HTTP API drivers

For a host that blocks outbound SMTP on every port, three drivers send over
HTTPS instead. Each is a `Transport`, so swapping one in changes how a message
travels and nothing else:

```go
mailgun.New(mailgun.Config{Domain: "mg.example.com", APIKey: key})   // EU: Endpoint: "https://api.eu.mailgun.net"
postmark.New(postmark.Config{ServerToken: token, MessageStream: "outbound"})
resend.New(resend.Config{APIKey: key})
```

| | Mailgun | Postmark | Resend |
|---|---|---|---|
| Sends | the raw MIME `mail` encoded — byte for byte what SMTP would send | JSON fields | JSON fields |
| Message-ID | kept | sent as a header | sent as a header, **and** as the `Idempotency-Key`, so a retry after a lost reply is not a duplicate |
| Bcc-only message | `undisclosed-recipients:;` | addressed to the sender, which Postmark requires | addressed to the sender, which Resend requires |
| `OnSent` id | Mailgun's id, for its logs | Postmark's `MessageID`, which its webhooks name | Resend's id, which its webhooks name |

A refusal is a `*mail.APIError` — provider, HTTP status, the provider's own
code and message — and is permanent when sending the same message again
cannot help: a 400, 413 or 422, except where the provider says the 422 is
about the account (Postmark's unconfirmed sender signature, Resend's
unverified domain), since the queued message should go out once someone fixes
it. Postmark's permanent codes are 300 (invalid request) and 406 (inactive
recipient). 401, 403, 404, 429 and 5xx are never permanent.

A 2xx whose body cannot be read is still a success: the provider accepted the
message, and reporting a failure would have a queue send it again.

The drivers are `net/http` and nothing else, so an application that uses none
of them links none of their SDKs. SES is not among them: its API needs SigV4
signing, and its SMTP endpoint needs only `mail/smtp`.

A generated project picks one with `MAIL_MAILER` — `log`, `smtp`, `mailgun`,
`postmark` or `resend` — and an unknown value stops the boot rather than
quietly logging every password reset in production.

## Limitations

No bounce or complaint webhook handling: the `Message-ID` — or the provider id
`OnSent` hands over — is what such a handler matches on, and receiving the
webhook is the application's. No connection reuse over SMTP: each send is one
conversation, which a queue makes irrelevant. No multi-transport routing or
failover.

## Testing the module

```bash
go test ./...
GOWORK=off go test ./...   # as a published module
```
