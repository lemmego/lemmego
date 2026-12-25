# lemmego/notify

One notification, delivered over several channels.

A notification is a type that names the channels it goes out on. Each channel
then asks, by type assertion, whether that notification implements the one
optional interface the channel understands.

```go
type Followed struct {
    ActorID     uint64
    ActorHandle string
}

func (Followed) Via(notify.Notifiable) []string {
    return []string{database.Name, broadcast.Name}
}

// database
func (Followed) NotificationType() string { return "followed" }
func (f Followed) ToDatabase(context.Context, notify.Notifiable) (any, error) {
    return map[string]any{"actor_id": f.ActorID, "handle": f.ActorHandle}, nil
}

// broadcast
func (Followed) BroadcastEvent() string { return "notification.created" }
func (f Followed) ToBroadcast(context.Context, notify.Notifiable) (any, error) {
    return map[string]any{"type": "followed"}, nil
}

// Compile-time, one line, and it catches a method whose signature drifted.
var _ database.Storable     = Followed{}
var _ broadcast.Broadcastable = Followed{}
```

Then:

```go
notify.Send(ctx, user, Followed{ActorID: actor.ID, ActorHandle: actor.Handle})
```

## Send after the transaction commits, never inside it

This is the one rule that cannot be enforced from inside the library. Inside a
transaction, the broadcast fires before the row is visible, so a client that
refetches finds nothing — and if the transaction then rolls back, somebody has
been told about a notification that does not exist.

And fire only on a real state transition. An upsert written
`ON CONFLICT DO NOTHING` discards whether anything changed, so a notification
at that call site re-fires on every double-tap. Return whether a row was
actually inserted and send on that.

## Making a mismatch fail early

Go has no duck typing, so a `Via` that names a channel its notification cannot
satisfy is a **runtime** failure. Three things close it:

1. **Channel names are constants in the channel packages**, so `database.Name`
   is checked by the compiler and a typo is a build error. The core defines no
   channel names at all.
2. **A channel returns a named error**, never a silent skip:
   `*Followed says via "mail" but does not implement mail.Mailable (missing
   ToMail)`.
3. **`notifytest.Contract`** moves the check into your suite. This is the test
   an application owes itself the moment it defines a second notification:

```go
func TestNotificationsSatisfyTheirChannels(t *testing.T) {
    notifytest.Contract(t, notifier, notifytest.User{ID: "1"},
        notifications.All()...)
}
```

`All()` is three lines in your own notifications package, returning a zero
value of every type. A notification missing from it is not checked, which is
why the list and the types live together where a reviewer sees both.


## Asserting what was sent

`notifytest.Fake(a)` records what an apptest App sends instead of delivering
it — on every channel, the database channel included, through
`Notifier.Intercept` — until the test ends:

```go
sent := notifytest.Fake(a)
a.Post("/users/2/follow").ActingAs(ada).Send().AssertStatus(200)
sent.AssertSentTo[*notifications.Followed](grace)
sent.AssertSentOn[*notifications.Followed](grace, database.Name)
sent.AssertNotSentTo[*notifications.Followed](ada)
```

`AssertSentTimes`, `AssertNothingSent` and `AssertCount` complete it. A
channel `Via` names that is not wired still fails the send.

## Channels

| Channel | Package | Needs |
|---|---|---|
| `database` | `notify/channel/database` | a `Store`; stdlib only |
| `database` (SQL) | `notify/channel/database/sqlstore` | an `db.Connection` |
| `mail` | `notify/channel/mail` | a `*mail.Mailer` |
| `broadcast` | `notify/channel/broadcast` | a four-primitive `Publisher` |

The SQL store supports PostgreSQL, SQLite and MySQL. MySQL uses binary owner
and dedupe keys so the default case-insensitive collation cannot merge two
distinct recipient IDs or suppress a notification with a differently cased
dedupe key. Its `DATETIME` values are stored in UTC.

`database` is the record. `mail` and `broadcast` say it is there — which is
why a notification lists `database` first: the order in `Via` is the order of
delivery.

Write your own by implementing `notify.Channel`, and `notify.Supports` so
`Contract` can check it.

## Wiring

```go
&provider.Provider{}
```

With no `Channels` the provider builds them from what the application has,
once, at boot: the database channel over `db.Connection` (in `Table`, default
`notifications`) and the `*database.Inbox` that reads it (`provider.Inbox(a)`),
the broadcast channel over the broadcast hub, and the mail channel over
`*mail.Mailer` — queued when a queue is registered, inline when not. Its needs
on those services are optional, so it starts after them wherever it is listed;
with none of them the boot fails. Set `Channels` and they replace the defaults:

```go
&provider.Provider{Channels: []notify.Channel{database.New(store), mail.New(mailer)}}
```

The root package stays standard library only; the provider links the channels
it can default to. A recipient with no `MailAddress` method is mailed at its
exported `Email` field, with `Name` as the display name.

Use `sqlstore.SchemaStatements(conn.Dialect(), sqlstore.DefaultTable)` when
writing a versioned migration. Review the DDL and add the matching down
operation; the schema belongs to your application and must not be created at
boot.

## Behaviour and limits

**The root package is standard library only**, and a test enforces it. That
is why `Provider` lives in `notify/provider` rather than in the root: an
application that wants only in-app notifications should compile no SMTP client
and no WebSocket library.

**`Send` is synchronous.** The only slow channel is mail, and `mail.Queue`
already renders on the calling goroutine and enqueues a self-contained
message, so the deferral happens at the boundary that needed it. A
`notify.Queue` would have to serialise an arbitrary notification, which means
a name-to-type registry in both directions — the rot `mail.Queue` was designed
to avoid. A slow channel of your own should enqueue its own self-contained
payload, the way mail does.

**The unread count is a capped query, not a counter column.** It reads at most
`MaxUnread+1` entries from an unread index, so it is bounded regardless of how
many notifications the owner has. PostgreSQL and SQLite use a partial index;
MySQL uses a composite index with `read_at`. A counter column cannot express
`col = col + 1` through the ORM, needs raw SQL at
every write, and drifts the first time anybody prunes or deletes a row by
hand — and the symptom is a badge reading 3 forever that no log shows.

**Do not cache it.** An unread badge is state, not discovery, and it is the
thing the person just clicked.

**The store's methods are transitions, not CRUD.** Marking something read is
one conditional update whose affected row count is the answer, so two taps on
one bell cannot both report a change — and the owner is in every condition, so
one person cannot touch another's notifications even if a handler forgets to
check.

**`jsonb` does not preserve your key order**, because it stores a parsed form
— which is the same property that makes it indexable. Every key and value
survives, numbers included; a payload with duplicate keys is collapsed, so do
not build one.

## Not built

Notification preferences (`Via` takes the recipient so they can live in your
application, which is where the product decisions are) · digests and grouping
(the `dedupe_key` column is sized to double as a collapse key later) ·
`notify.Queue` · routes and an inbox UI (`database.Inbox` gives you the five
methods; the page is yours) · channel-level retry (`tasker`'s `ShouldRetry`
owns that).
