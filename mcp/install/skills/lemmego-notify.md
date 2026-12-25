## When to use this skill

When sending a notification over several channels — an in-app row, an email, a
live update — or when one channel of a notification silently did not arrive.

## Send after the transaction commits, never inside it

This is the one rule the library cannot enforce for you. Inside a transaction
the broadcast fires before the row is visible, so a client that refetches
finds nothing — and if the transaction then rolls back, somebody has been told
about a notification that does not exist.

And fire only on a **real state transition**. An upsert written
`ON CONFLICT DO NOTHING` discards whether anything changed, so a notification
at that call site re-fires on every double-tap. Return whether a row was
actually inserted and send on that.

## The two interfaces

A recipient is one method:

    func (u *User) NotifiableKey() (kind, id string) { return "user", strconv.FormatUint(u.ID, 10) }

That pair is the whole contract. Everything else a channel needs — an email
address, a broadcast channel name — is a **separate optional interface
declared beside that channel**, so the core never learns what an email address
is. The mail channel needs nothing more from a model with an exported string
`Email` field (and `Name` for the display name); implement
`MailAddress() (mail.Address, bool)` only to choose another address, or to
return false for an unconfirmed one. `lemmego new` with auth and notify writes
`NotifiableKey` for `*models.User` in `internal/models/user_notifiable.go`.

A notification names its channels:

    func (n *Followed) Via(to notify.Notifiable) []string {
        return []string{database.Name, broadcast.Name}
    }

Two things about `Via`. Returning `nil` is a legitimate answer, not an error —
somebody who muted this kind of notification gets no channels. And **the order
is honoured**: name `database` before `broadcast` so the row exists before
anything tells a browser to go and look for it.

## Use the channel packages' constants

`database.Name`, not `"database"`. Go has no duck typing, so a `Via` that
names a channel its notification cannot satisfy is a **runtime** failure. The
constants make a typo a build error, and the core defines no channel names at
all.

A channel that cannot satisfy a notification returns a named error rather than
skipping silently:

    *Followed says via "mail" but does not implement mail.Mailable (missing ToMail)

## Write the contract test

The moment a project has a second notification, it owes itself this:

    func TestNotificationsSatisfyTheirChannels(t *testing.T) {
        notifytest.Contract(t, notifier, notifytest.User{ID: "1"},
            notifications.All()...)
    }

`All()` is three lines in your own notifications package returning a zero value
of every type. **A notification missing from it is not checked**, which is why
the list and the types live in the same package where a reviewer sees both.

## Asserting what was sent

`sent := notifytest.Fake(a)` records every notification for that App instead
of delivering it — the database channel too, so assert with
`sent.AssertSentTo[notifications.Followed](grace)` or
`AssertSentOn[…](grace, database.Name)`, not by reading the notifications
table. An unwired channel in `Via` still fails the send.

## Wiring

    &notifyprovider.Provider{} // notifyprovider "lemmego.org/notify/provider"

With no `Channels` it builds them from what is registered, once, at boot: the
database channel over `db.Connection` (table `notifications`, `Table:` moves
it) and the `*database.Inbox` that reads it — `notifyprovider.Inbox(c.App())`
— the broadcast channel over the broadcast hub (`private-<kind>.<id>`), and
mail over `*mail.Mailer`, queued when a queue is registered and inline when
not. It declares those services as optional needs, so it starts after them
wherever it is listed; with none, the boot fails naming them. **Do not write
a provider of your own to build these** — that is the glue this replaces.

Set `Channels` to choose them yourself; they replace the defaults entirely and
no inbox is registered (register `database.NewInbox(store)` yourself if you
need it):

    &notifyprovider.Provider{Channels: []notify.Channel{database.New(store), mail.New(mailer, mail.WithLocale(fn))}}

## The migration is yours

    statements := sqlstore.SchemaStatements(conn.Dialect(), sqlstore.DefaultTable)

Put those statements in a versioned application migration, add a matching down
operation, and review the DDL before applying it. Do not create the table at
application boot.

## Limits worth knowing

- The SQL store ships statements for **Postgres, SQLite and MySQL**. Other
  dialects are refused rather than emitting unsupported DDL.
- `ErrNoNotifier` means nothing is installed; `ErrNoChannel` means `Via` named
  something that is not registered.

## Check first

`search-docs` section `notifications`, `module-api` on `notify`.
