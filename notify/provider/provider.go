// Package provider wires a notifier into an application.
//
// It is a subpackage rather than part of notify, and that is the whole point:
// importing app pulls in api's own dependency closure — a Postgres driver
// among them, through db — so a root package that offered the provider
// would charge every consumer for it. lemmego/log's 289 modules were the same
// mistake. The root package is standard library only, and a test holds that
// line; everything that needs the container lives here.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"lemmego.org/app"
	"lemmego.org/broadcast"
	"lemmego.org/db"
	"lemmego.org/event"
	lmail "lemmego.org/mail"
	"lemmego.org/notify"
	bcastchan "lemmego.org/notify/channel/broadcast"
	dbchan "lemmego.org/notify/channel/database"
	"lemmego.org/notify/channel/database/sqlstore"
	mailchan "lemmego.org/notify/channel/mail"
	"lemmego.org/tasker"
)

// Publisher is the optional interface a channel implements when it has files
// for `lemmego publish` — a migration, a configuration stub.
//
// Provider collects them from its channels, so an application registers one
// provider however many channels it wires, and the file's content stays in
// the package that owns the schema. The alternative was a migration constant
// in the core describing a table it has never read, which is how a schema and
// the queries against it drift apart.
type Publisher interface {
	Publishables() []*app.Publishable
}

// Provider wires a notifier into an application.
//
// With no Channels it builds them from what the application has, once, at
// boot:
//
//   - database (database.Name), over the application's connection
//     (db.Connection) in the notifications table — and the inbox that reads
//     it, registered as *database.Inbox (see Inbox);
//   - mail (mail.Name), over the application's *mail.Mailer, queued when the
//     application has a queue and sent inline when it has none;
//   - broadcast (broadcast.Name), over the application's broadcast hub,
//     publishing to private-<kind>.<id>.
//
// Each is built only when its service is registered, so &Provider{} in a
// project with a database and mail wires those two. Set Channels and they
// replace the defaults entirely: a value you could have written yourself,
// and yours wins.
type Provider struct {
	// Channels are the channels to wire. Empty means the defaults above;
	// with no default available either, the boot fails rather than build a
	// notifier that silently delivers nothing.
	Channels []notify.Channel

	// Table is the database channel's table when it is a default. Empty is
	// sqlstore.DefaultTable ("notifications").
	Table string

	// Events dispatches this package's events — notify.Sending, notify.Sent
	// and notify.Failed — to the application's typed listeners:
	//
	//	event.Listen(a, func(ctx context.Context, e notify.Failed) error { … })
	//
	// and, for v0.7's string listeners, under the names in events.go (the
	// string events are deprecated and removed in v0.9.0).
	//
	// Off by default, and not because it is expensive: the notifier does not
	// wait on a listener's verdict, so a listener's error is logged rather
	// than returned to Send. Turning this on is a statement that the
	// listeners are observers.
	Events bool

	// EventSink receives this notifier's events directly, without going
	// through the application's emitter.
	//
	// It exists for observers that want the typed event rather than the
	// emitter's untyped payload — observe/watch/observenotify is the first —
	// and it composes with Events rather than competing with it: set both,
	// and both are called.
	EventSink notify.Listener

	notifier *notify.Notifier
	channels []notify.Channel // what Provide wired: Channels, or the defaults
}

func (p *Provider) Provide(a *app.ProviderContext) error {
	p.channels = p.Channels
	if len(p.channels) == 0 {
		defaults, err := p.defaults(a)
		if err != nil {
			return err
		}
		if len(defaults) == 0 {
			// Refused rather than left empty. A notifier with no channels
			// accepts every Send, delivers nothing, and reports no error —
			// it would look like an application that simply never notifies
			// anybody.
			return errors.New("notify: Provider has no channels and none to default to; " +
				"register a database connector, the mail provider or the broadcast provider before it, or set Channels")
		}
		p.channels = defaults
	}

	// Collected rather than set one at a time, because WithEventSink holds a
	// single slot: two calls would leave the second in sole possession, and
	// an application that bridged to the emitter and then attached an
	// observer would lose the bridge without being told.
	var sinks []notify.Listener
	if p.Events {
		sinks = append(sinks, func(ctx context.Context, e notify.Event) {
			// DispatchContext rather than Dispatch, so a listener on the
			// application's emitter sees the same request the notification
			// was sent during. api v0.10.0 is what made that possible;
			// before it the bridge lost the context here.
			a.DispatchContext(ctx, e.EventName(), e)
			if err := event.DispatchValueTo(a.Events(), ctx, e); err != nil {
				slog.ErrorContext(ctx, "a notification event listener failed", "event", e.EventName(), "error", err)
			}
		})
	}
	if p.EventSink != nil {
		sinks = append(sinks, p.EventSink)
	}

	opts := []notify.Option{}
	if len(sinks) > 0 {
		opts = append(opts, notify.WithEventSink(fanOut(sinks)))
	}

	p.notifier = notify.NewWithOptions(p.channels, opts)
	if err := a.Register(p.notifier); err != nil {
		return err
	}
	// The process-wide fallback; one that shares its process (apptest) only
	// fills an empty slot. See app.WithSharedProcess.
	if !app.SharesProcess(a) {
		notify.SetGlobal(p.notifier)
	} else {
		notify.SwapGlobal(nil, p.notifier)
	}
	return nil
}

// defaults builds the channels the application's services allow, in the
// order a notification usually names them: the row first, then the push
// and the email that point at it.
func (p *Provider) defaults(a *app.ProviderContext) ([]notify.Channel, error) {
	var channels []notify.Channel
	if conn, ok := app.Lookup[db.Connection](a); ok && conn != nil {
		table := p.Table
		if table == "" {
			table = sqlstore.DefaultTable
		}
		// The application's own pool — one pool, one set of limits.
		store, err := sqlstore.New(conn, sqlstore.WithTable(table))
		if err != nil {
			return nil, fmt.Errorf("notify: the default database channel: %w", err)
		}
		channels = append(channels, dbchan.New(store))
		// The reader shares the store the channel writes through: two
		// stores over one table would be two caches of one truth.
		if _, ok := app.Lookup[*dbchan.Inbox](a); !ok {
			if err := a.Register(dbchan.NewInbox(store)); err != nil {
				return nil, err
			}
		}
	}
	if hub, ok := app.Lookup[*broadcast.Hub](a); ok && hub != nil {
		channels = append(channels, bcastchan.New(hubPublisher{hub: hub}))
	}
	if mailer, ok := lmail.Get(a); ok && mailer != nil {
		// Queued when there is a queue to put it on: an SMTP conversation
		// does not belong on the request path. Without one, Queue would fail
		// every send, so the mail goes inline.
		_, hasQueue := app.Lookup[*tasker.Manager](a)
		channels = append(channels, mailchan.New(mailer, mailchan.WithQueue(hasQueue)))
	}
	return channels, nil
}

// hubPublisher adapts the broadcast hub to the broadcast channel's
// primitives.
type hubPublisher struct{ hub *broadcast.Hub }

func (h hubPublisher) Publish(ctx context.Context, channel, name string, data json.RawMessage) error {
	event, err := broadcast.NewEvent(name, data)
	if err != nil {
		return err
	}
	return h.hub.Publish(ctx, broadcast.Channel(channel), event)
}

// Inbox resolves the inbox the default database channel registered, for the
// routes that list and mark notifications. Lookup rather than Get, so a page
// rendered without notifications loses the feature rather than the page.
//
//	inbox, ok := notifyprovider.Inbox(c.App())
//	rows, next, err := inbox.Page(c, user, database.Cursor{})
func Inbox(a app.App) (*dbchan.Inbox, bool) {
	return app.Lookup[*dbchan.Inbox](a)
}

// Needs orders the provider after the services its default channels are
// built over — all optional: each default exists only when its service does.
func (p *Provider) Needs() []app.Key {
	return []app.Key{
		app.KeyOf[db.Connection]().Optional(),
		app.KeyOf[*lmail.Mailer]().Optional(),
		app.KeyOf[*broadcast.Hub]().Optional(),
		app.KeyOf[*tasker.Manager]().Optional(),
	}
}

// Provides declares the notifier and the inbox.
func (p *Provider) Provides() []app.Key {
	return []app.Key{app.KeyOf[*notify.Notifier](), app.KeyOf[*dbchan.Inbox]()}
}

// init teaches the notify package how to find a context's application's
// notifier, which it cannot import app to do itself.
func init() {
	notify.SetContextResolver(func(ctx context.Context) (*notify.Notifier, bool) {
		a, ok := app.FromContext(ctx)
		if !ok {
			return nil, false
		}
		n, _ := app.Lookup[*notify.Notifier](a)
		return n, true
	})
}

// AddPublishables collects the files this notifier's channels want published.
//
// Walking the channels rather than holding the content here is what lets the
// package that owns a schema own its migration too. The alternative was a
// migration constant in this package describing a table it has never read,
// which is how a schema and the queries against it drift apart.
func (p *Provider) AddPublishables() []*app.Publishable {
	var out []*app.Publishable
	for _, channel := range p.wired() {
		if publisher, ok := channel.(Publisher); ok {
			out = append(out, publisher.Publishables()...)
		}
	}
	return out
}

// Shutdown closes any channel that holds something worth closing.
//
// A channel that does not implement io.Closer is left alone. The errors are
// collected rather than returned on the first failure, so one channel that
// cannot close does not strand the others open.
func (p *Provider) Shutdown(ctx context.Context) error {
	if p.notifier != nil {
		notify.SwapGlobal(p.notifier, nil)
	}
	var errs []error
	for _, channel := range p.wired() {
		if closer, ok := channel.(io.Closer); ok {
			if err := closer.Close(); err != nil {
				errs = append(errs, &notify.ChannelError{Channel: channel.Name(), Err: err})
			}
		}
	}
	return joinErrors(errs)
}

func joinErrors(errs []error) error { return errors.Join(errs...) }

// wired is the channels Provide wired, or the ones configured before it ran.
func (p *Provider) wired() []notify.Channel {
	if p.channels != nil {
		return p.channels
	}
	return p.Channels
}

// Get resolves the notifier from the container.
func Get(a app.App) (*notify.Notifier, bool) { return app.Lookup[*notify.Notifier](a) }

// fanOut calls every sink, and keeps going when one of them panics.
//
// The notifier already contains a panic in the sink, so an observer cannot
// fail the delivery it is observing. That protects the call as a whole,
// which is not the same as protecting each member: without this, a panic in
// the first sink would silently cost the second its event. log.Fanout
// records the same lesson about its handlers.
func fanOut(sinks []notify.Listener) notify.Listener {
	return func(ctx context.Context, e notify.Event) {
		for _, sink := range sinks {
			func() {
				defer func() {
					if recovered := recover(); recovered != nil {
						slog.ErrorContext(ctx, "notify: an event sink panicked",
							"event", e.EventName(), "panic", recovered)
					}
				}()
				sink(ctx, e)
			}()
		}
	}
}
