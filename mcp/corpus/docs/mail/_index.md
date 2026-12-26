---
title: Mail
type: docs
prev: docs/scheduling
next: docs/notifications/
weight: 128
sidebar:
  open: true
---

`lemmego/mail` sends transactional email — a verification link, a password
reset, a weekly digest. A *mailable* describes the message, a renderer builds
the HTML and text bodies, a transport sends it, and
[`tasker`](/docs/queue) keeps it off the request.

## Install

```shell
go get lemmego.org/mail
```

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
        Subject: "Welcome to Example",
        HTML:    html,
        Text:    text,
    }, nil
}

// in a handler
return mail.Queue(c, Welcome{User: user})
```

## Register the provider

```go
import (
    "lemmego.org/mail"
    _ "lemmego.org/mail/transports" // smtp, mailgun, postmark, resend, brevo
)

&mail.Provider{}
```

The provider reads its configuration, `mail.Config`, from `MAIL_*` once,
before anything starts, and builds the transport `MAIL_MAILER` names:

| `MAIL_MAILER` | Transport | Reads |
|---|---|---|
| `log`, or unset with no `MAIL_HOST` | the [log transport](#the-log-transport) | — |
| `smtp`, or unset with `MAIL_HOST` set | [SMTP](#smtp-configuration) | `MAIL_HOST`, `MAIL_PORT`, `MAIL_USERNAME`, `MAIL_PASSWORD`, `MAIL_ENCRYPTION`, `MAIL_EHLO_DOMAIN`, `MAIL_TIMEOUT` |
| `mailgun` | [Mailgun](#http-api-drivers) | `MAILGUN_DOMAIN`, `MAILGUN_SECRET`, `MAILGUN_ENDPOINT` |
| `postmark` | [Postmark](#http-api-drivers) | `POSTMARK_TOKEN`, `POSTMARK_MESSAGE_STREAM` |
| `resend` | [Resend](#http-api-drivers) | `RESEND_KEY` |
| `brevo` | [Brevo](#http-api-drivers) | `BREVO_API_KEY` |

The other settings:

| Env variable | Default |
|---|---|
| `MAIL_FROM_ADDRESS` | — the sender of a message that names none |
| `MAIL_FROM_NAME` | `APP_NAME` |
| `MAIL_TEMPLATES` | `resources/mail` |
| `MAIL_LOG_BODIES` | `true` outside production, `false` in it |

A transport is available once its package is imported: the blank import of
`lemmego.org/mail/transports` registers all five, and importing just one —
`_ "lemmego.org/mail/smtp"` — keeps the others out of your binary. A
`MAIL_MAILER` naming a transport nobody registered stops the boot with every
other configuration problem, so a typo cannot quietly log every password reset
in production instead of sending it.

{{< callout type="info" >}}
**With `MAIL_MAILER` unset and no `MAIL_HOST`, mail is written to the log
rather than sent.** This keeps a fresh checkout from emailing real people the
first time a fixture is seeded. It warns in production, so an unset transport
cannot quietly become the reason nothing arrives.
{{< /callout >}}

To decide something in code, give the provider a `Configure` hook. It runs
after the environment is read, so it has the last word:

```go
&mail.Provider{Configure: func(cfg *mail.Config, c *app.ConfigContext) {
    cfg.From = mail.Address{Name: "Example", Email: "hello@example.com"}
}}
```

`Provider.Transport` replaces the configured transport outright, whatever
`MAIL_MAILER` says — a test passes `mailtest.Recorder` there — and
`Provider.Renderer` replaces the template renderer.

### A transport of your own

Register it under a name, from an `init` in its package, and select it with
`MAIL_MAILER`:

```go
func init() {
    mail.RegisterTransport("sendgrid", func(cfg *mail.Config) (mail.Transport, error) {
        return sendgrid.New(os.Getenv("SENDGRID_API_KEY")), nil
    })
}
```

The factory receives the resolved `*mail.Config`. `mail.Transports()` lists
the names registered.

## Sending and queueing

```go
mail.Send(ctx, mailable)    // delivers on the calling goroutine
mail.Queue(ctx, mailable)   // hands it to tasker
```

Both send through the mailer of the application `ctx` belongs to — a
request's `c`, a job's or a command's context, `a.Ctx()` in a
test — so pass the context you were given rather than `context.Background()`.
`mail.From(ctx)` returns that `*mail.Mailer` itself, or nil when there is
none.

**Prefer `Queue` for anything triggered by a request.** An SMTP conversation
is several round trips to someone else's server, and a relay having a slow
minute should not become a slow minute for the person who just signed up.

`Queue` needs `lemmego/queue` registered and a worker running. The provider
registers the job on **every** process, worker included — a worker needs the
factory to rebuild the job, and the same provider list boots both.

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
```

```go
mail.NewRenderer("resources/mail")        // from disk; the default
mail.FSRenderer(embedded, "mail")         // from an embed.FS
```

Override the directory with `MAIL_TEMPLATES`, or `cfg.Templates` in a
`Configure` hook.

**A plain-text alternative is generated from the HTML** when there is no
`.gotxt` beside it, via `mail.TextFromHTML`. It keeps link targets — a text part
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
src := m.Embed("logo.png", logo)      // returns "cid:logo.png", for <img src="…">
```

**Bcc recipients are on the envelope only.** No header names them, so one
reader cannot learn who else received the message. A message with only Bcc
recipients is valid and goes out addressed to `undisclosed-recipients:;`.
Each mailbox receives the message once, however many of To, Cc and Bcc name
it.

An **inline** attachment is part of the HTML body rather than a download. Use
one for a logo: most mail clients block remote images, but they show an
embedded one. Its content id is its filename, so your template can refer to it
before the message exists: `<img src="cid:logo.png">`.

The content type comes from `Attachment.ContentType` if you set it, then from
the file extension, then from the first bytes of the file.

{{< callout type="warning" >}}
**Attachments travel inside the queued job.** A worker may not share the web
process's disk, so the bytes go into the job payload. That is fine for an
invoice. For anything large, send it with `Send` rather than `Queue`, or link
to the file instead.
{{< /callout >}}

## Message-ID

Every message gets a `Message-ID` when it is built — on the process that
called `Queue`, so you know the id the moment `Queue` returns, and it stays
the same on every retry. It is what a provider's bounce or complaint webhook
names. If you want to store it beside the record the message is about, build
the message first:

```go
mailer := mail.Global()                 // or mail.Get(app)
message, err := mailer.Prepare(ctx, Invoice{Order: order})
if err != nil {
    return err
}
order.MessageID = message.MessageID     // match a bounce back to the order
return mailer.QueueMessage(ctx, message)
```

Set `Message.MessageID` yourself if you want to choose it.

## Validation

A message is checked before a transport is dialled, so a bug surfaces as an
error in your logs rather than as a connection to a relay that rejects it —
or accepts it.

| Refused | Why |
|---|---|
| No recipient in To, Cc or Bcc | Nothing to send to |
| No subject | A blank subject line is always a bug |
| **Neither body** | An empty message is always a bug, and a relay that accepts it has published the bug to a real person |
| An invalid address in To, Cc, Bcc or Reply-To | Caught here rather than mid-conversation |
| No sender anywhere, or an invalid one | Not the mailable's, not the mailer's default |
| A header value with a line break | **Header injection**: a value taken from a request could otherwise add a `Bcc:` of an attacker's choosing |
| A header the message writes itself (`From`, `To`, `Cc`, `Reply-To`, `Subject`, `Date`, `Message-ID`, the MIME headers) | Set the field instead. Two `From` headers make a message fail DMARC |
| An attachment with no filename, an unreadable content type, or a content id used twice | The message could not be encoded correctly |

Non-ASCII headers are RFC 2047 encoded, so a subject with an em dash or a name
with an accent arrives readable rather than as mojibake.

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
`starttls` otherwise.

{{< callout type="warning" >}}
**The alternate ports matter more than they look.** A cloud platform that
blocks outbound SMTP to stop its customers sending spam blocks 25, 465 and
587 — so 2465 and 2587 are what every relay publishes for people deploying
there, and exactly what somebody reaches for after a dial to 465 times out.

Guessing STARTTLS for 2465 is the bad failure: the server is waiting for a TLS
ClientHello and gets a plaintext EHLO, so there is no clean refusal to read.
It hangs until something times out, which looks identical to the blocked port
that sent you there.
{{< /callout >}}

`Timeout` bounds the whole conversation, because a relay having a slow minute
must not hold a worker indefinitely.

`LocalName` is the name your server gives in `EHLO` (`MAIL_EHLO_DOMAIN`). Set it to your sending domain. Left empty it is
`localhost`, and many spam filters score a public server calling itself
localhost against you.

### Authentication

With a `Username`, the transport picks from what the relay advertises:
`PLAIN`, then `LOGIN`, then `CRAM-MD5`. Microsoft 365 offers `LOGIN` but not
`PLAIN`, and this order covers it without any configuration. If the relay
offers none of them, you get an error that says so.

Set `Config.Auth` to choose yourself. For a mailbox that no longer accepts a
password, such as Gmail or Microsoft 365 with modern auth, use OAuth 2.0:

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

`smtp.LoginAuth` chooses `LOGIN` explicitly. Both refuse to send a credential
over a connection that is neither encrypted nor to localhost.

`InsecureSkipVerify` exists for a local relay with a self-signed certificate
and for nothing else. Against a real relay it makes the TLS pointless, since
an interceptor can present any certificate and read every message.

## HTTP API drivers

Some hosts block outbound SMTP on every port. If yours does, send over HTTPS
instead. Each driver is a `Transport`, so swapping one in changes how a message
travels and nothing else:

```go
import (
    "lemmego.org/mail/brevo"
    "lemmego.org/mail/mailgun"
    "lemmego.org/mail/postmark"
    "lemmego.org/mail/resend"
)

mailgun.New(mailgun.Config{Domain: "mg.example.com", APIKey: key})
postmark.New(postmark.Config{ServerToken: token, MessageStream: "outbound"})
resend.New(resend.Config{APIKey: key})
brevo.New(brevo.Config{APIKey: key})
```

For Mailgun's EU region, set `Endpoint: "https://api.eu.mailgun.net"`.

| | Mailgun | Postmark | Resend | Brevo |
|---|---|---|---|---|
| Sends | the same MIME message SMTP would send | JSON fields | JSON fields | JSON fields |
| Message-ID | kept | sent as a header | sent as a header and as the `Idempotency-Key`, so a retry after a lost reply is not a duplicate | sent as a header |
| A Bcc-only message | addressed to `undisclosed-recipients:;` | addressed to the sender, which Postmark requires | addressed to the sender, which Resend requires | addressed to the sender |
| `OnSent` receives | Mailgun's id, for its logs | Postmark's `MessageID`, which its webhooks name | Resend's id, which its webhooks name | Brevo's `messageId`, which its webhooks name |

Postmark, Resend and Brevo webhooks name their own id rather than your
Message-ID, so use `OnSent` to store it if you handle bounces:

```go
postmark.Config{
    ServerToken: token,
    OnSent: func(ctx context.Context, m *mail.Message, id string) {
        // save id beside m.MessageID
    },
}
```

The drivers use `net/http` and no provider SDK. Each request has a 30-second
timeout unless you pass your own `Client`. For Amazon SES, use its SMTP
endpoint with `mail/smtp`.

A refusal is a `*mail.APIError` carrying the provider, the HTTP status, and
the provider's own code and message.

### Brevo tags

Brevo groups messages in its statistics and webhooks by **tag**. Set them in
the `X-Mailin-Tag` header, comma separated — the header Brevo's SMTP relay
reads, so the same mailable tags its messages whether you send through
Brevo's relay with `mail/smtp` or through its API with `mail/brevo`:

```go
return &mail.Message{
    To:      []mail.Address{{Email: w.User.Email}},
    Subject: "Welcome to Example",
    HTML:    html,
    Headers: map[string]string{brevo.TagHeader: "welcome, onboarding"},
}, nil
```

The API transport turns the header into Brevo's `tags` field and does not send
the header itself. `brevo.TagHeader` is the string `"X-Mailin-Tag"`.

## Failures and retries

A queued message that fails **permanently** is failed at once instead of
retried. Retrying a mailbox that does not exist is not harmless: each attempt
is another refusal recorded against your sending reputation.

| Failure | Permanent? |
|---|---|
| The message is invalid (any `Validate` error) | Yes |
| SMTP: a 5xx reply to a recipient, to `DATA`, or to the message body | Yes |
| SMTP: a 5xx reply to `AUTH` or `MAIL FROM` | No — that is your account's configuration, and once you fix it the queued mail still goes out |
| SMTP: any 4xx reply — greylisting, a full mailbox, a busy relay | No |
| HTTP: a 400, 413 or 422 | Yes, except a 422 about your account (Postmark's unconfirmed sender signature, Resend's unverified domain) |
| HTTP: Postmark error codes 300 (invalid request) and 406 (inactive recipient) | Yes |
| HTTP: 401, 403, 404, 429 or any 5xx | No |
| A dropped connection or a timeout | No |
| `ErrNoMailer` on a worker | No — a deployment to fix |

Use `mail.IsPermanent(err)` to ask the same question in your own code. If you
write a transport, mark a failure that retrying cannot fix with
`mail.Permanent(err)`.

**A refused recipient sends to nobody.** Over SMTP, the message is aborted
before `DATA` rather than delivered to the others. A partial delivery reported
as a failure would be retried, and everyone who already got it would get it
again. The error is a `*smtp.RejectedError` naming every refused recipient. It
is permanent only when every refusal is, since a greylisted mailbox may accept
the message on a retry:

```go
var rejected *smtp.RejectedError
if errors.As(err, &rejected) {
    for _, r := range rejected.Rejections {
        // r.Recipient, r.Err.Code, r.Err.Msg
    }
}
```

Once the provider has accepted a message, a later hiccup is not reported as a
failure: a failed SMTP `QUIT`, or an HTTP 2xx whose body cannot be read.
Reporting it would make the queue send the message twice.

## Testing

To assert on what an application sent — which Mailable, to whom, with what
subject — fake the mailer for one App:

```go
mails := mailtest.Fake(a)
a.Post("/register").JSON(in).Send().AssertStatus(201)
mails.AssertSent[*mailables.Welcome](func(m *mailables.Welcome) bool { return m.Name == "Ada" })
msg := mails.AssertSentTo("ada@example.com")
```

See [Testing](/docs/testing#mail) for the whole surface. For checks at the
transport level, `Recorder` is a transport that records:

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

## The log transport

`mail.NewLogTransport()` is what you get by default.

Outside production it logs the **rendered bodies** too, because there the log
is the only inbox there is — a verification email whose link is never printed
looks like a broken feature rather than an unconfigured transport. In
production it records only the envelope (recipients, subject, Message-ID,
attachment names and sizes): those links are working credentials,
and a log is read by more people and kept far longer than an inbox.

`MAIL_LOG_BODIES` overrides the decision in either direction.

```shell
MAIL_LOG_BODIES=false   # a staging box that must not log credentials
```

{{< callout type="warning" >}}
Mail is queued, so it is the **worker** that writes these records, not the web
process. If nothing appears after a sign-up, check that a worker is running
before suspecting the mailer.
{{< /callout >}}

## Writing in the reader's language

Put a translated body in a subdirectory named after the language, beside the
one you already have:

```
resources/mail/
  verify_email.gohtml
  fr/verify_email.gohtml
```

and tell the provider where to find the language:

```go
&mail.Provider{Locale: i18n.LocaleOf}
```

A template you have not translated yet falls back on its own, so you can
translate one body at a time. A hand-written `.gotxt` text part in the base
directory is still used.

See [Localization](/docs/localization#translating-email) for the whole picture,
including mailing somebody in the language *they* chose.

## Limitations

One transport at a time: no multi-transport routing or failover. No bounce or
complaint webhook handling — receive the provider's webhook in your own route
and match it on the [Message-ID](#message-id) or the `OnSent` id. Each SMTP
send is its own connection; with a queue that costs nothing you will notice. For multi-channel delivery — an email *and* an in-app record from one
call — see [Notifications](/docs/notifications/).

## Next steps

- [Queue](/docs/queue) — the worker that `mail.Queue` hands messages to.
- [Notifications](/docs/notifications/) — sending over several channels at once.
