// Package provider wires broadcast into a Lemmego application.
//
// It is a subpackage rather than part of broadcast, for the reason
// lemmego/log's 289 modules recorded: importing app pulls in api's own
// dependency closure, so a root package that offered the provider would
// charge every consumer for it — including lemmego/notify, which wants
// nothing but the Event type. cache put its provider in its root and
// consequently requires api; this does not.
package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"time"

	"lemmego.org/app"
	"lemmego.org/auth"

	"lemmego.org/broadcast"
	redisbus "lemmego.org/broadcast/bus/redis"
	"lemmego.org/broadcast/transport/sse"
	"lemmego.org/broadcast/transport/ws"
	"lemmego.org/event"
)

// DefaultPrefix is where the endpoints mount.
const DefaultPrefix = "/broadcast"

// Provider mounts the realtime endpoints and wires the hub into the
// container.
type Provider struct {
	// Prefix is where the endpoints mount. Default "/broadcast".
	Prefix string

	// Transports to mount. Empty means both.
	Transports []string

	// Configure changes the broadcast settings after they are read from
	// BROADCAST_* and before they are validated:
	//
	//	&broadcastprovider.Provider{Configure: func(s *broadcastprovider.Settings, c *app.ConfigContext) {
	//	    s.AllowedOrigins = append(s.AllowedOrigins, "https://admin.example.com")
	//	}}
	//
	// The allowlist defaults to the application's APP_URL and is never
	// empty: a WebSocket is not subject to CORS, and an unset allowlist is
	// the difference between a private channel and a public one.
	Configure func(s *Settings, c *app.ConfigContext)

	// Bus is the bus to use, over BROADCAST_BUS. Nil leaves the choice to
	// BROADCAST_BUS: memory, the in-process bus — a supported mode for a
	// single binary and not a degraded one — or redis.
	Bus broadcast.Bus

	// BusFor resolves the bus from the container, for a bus that needs
	// configuration or a connection the options cannot reach — which is
	// every bus that crosses a process boundary.
	//
	// A function rather than a value for the reason auth's SocialStore
	// records: a provider list is written before the container exists. It is
	// called once during Provide, and an error fails the boot — which is the
	// point. A bus that was asked for and cannot be reached must not quietly
	// become the in-process one.
	//
	// Takes precedence over Bus and BROADCAST_BUS.
	BusFor func(a app.App) (broadcast.Bus, error)

	// DrainOnSignal installs its own SIGINT/SIGTERM watcher as a fallback.
	//
	// Needed only against an api that does not dispatch app.ServerStopping
	// before http.Server.Shutdown: a provider's own Shutdown runs *after*
	// Shutdown, far too late to release the connections holding it.
	// signal.Notify multicasts, so this does not steal the signal from the
	// application's own handler.
	DrainOnSignal bool

	// Config is passed to the hub, less the bus and authorizer, which this
	// provider supplies.
	Config broadcast.Config

	rules   []rule
	hub     *broadcast.Hub
	origins []string
	once    sync.Once
}

var (
	_ app.Provider         = (*Provider)(nil)
	_ app.RouteProvider    = (*Provider)(nil)
	_ app.ShutdownProvider = (*Provider)(nil)
	_ app.ConfigLoader     = (*Provider)(nil)
)

// authContext is what a channel rule is handed.
type authContext = app.Context

// Channel registers an authorization rule.
//
// The pattern is a literal channel name with {brace} placeholders, matched by
// exact segment on ".". The callback runs on the connection's own goroutine,
// once per channel per connection, and again for any channel added
// mid-connection — because a connection that can add channels later must not
// be able to add one it was never entitled to.
//
// It receives a real app.Context, so auth, the session and the container all
// work and auth.UserAs returns the project's own user type.
//
//	provider.Channel("private-post.{id}", func(c app.Context, p provider.Params) error {
//	    user, ok := auth.UserAs[*models.User](c)
//	    if !ok {
//	        return broadcast.ErrUnauthenticated
//	    }
//	    return policies.Post(c).ViewRealtime(user, p.Get("id"))
//	})
func (p *Provider) Channel(pattern string, authorize func(c app.Context, params Params) error) *Provider {
	p.rules = append(p.rules, rule{
		segments:  strings.Split(pattern, "."),
		authorize: authorize,
	})
	return p
}

// Presence registers who may join a presence channel, and who they are once
// they have. The pattern is matched as Channel's is; the callback decides as
// a Channel rule does — broadcast.ErrUnauthenticated, broadcast.ErrForbidden,
// or nil — and returns the member every subscriber sees. A member with no
// ID is the signed-in user (auth.UserID):
//
//	provider.Presence("presence-room.{id}", func(c app.Context, p provider.Params) (broadcast.Member, error) {
//	    user, ok := auth.UserAs[*models.User](c)
//	    if !ok {
//	        return broadcast.Member{}, broadcast.ErrUnauthenticated
//	    }
//	    return broadcast.Member{Info: map[string]string{"name": user.Name}}, nil
//	})
//
// Two tabs of one user are one member, joining with the first connection and
// leaving with the last.
func (p *Provider) Presence(pattern string, member func(c app.Context, params Params) (broadcast.Member, error)) *Provider {
	p.rules = append(p.rules, rule{
		segments: strings.Split(pattern, "."),
		member:   member,
	})
	return p
}

// OwnSubject allows a channel whose {subject} placeholder is the signed-in
// user's own id.
//
// The comparison is against the string auth.UserID returns, which is the
// string UserProvider.GetID returns even where the column is an integer.
// Comparing an integer to a string with == is the mistake this helper exists
// to prevent.
func OwnSubject(c app.Context, params Params) error {
	subject, ok := auth.UserID(c)
	if !ok || subject == "" {
		return broadcast.ErrUnauthenticated
	}
	if params.Get("subject") != subject {
		return broadcast.ErrForbidden
	}
	return nil
}

func (p *Provider) Provide(a *app.ProviderContext) error {
	settings, err := app.RequireConfig[Settings](a, "broadcast")
	if err != nil {
		return err
	}
	p.origins = append([]string(nil), settings.AllowedOrigins...)
	if p.Prefix == "" {
		p.Prefix = DefaultPrefix
	}
	if len(p.Transports) == 0 {
		p.Transports = []string{sse.Name, ws.Name}
	}

	// Installed by default, so private-user.<me> works with no configuration
	// — which is what lemmego/notify publishes to.
	p.Channel("private-user.{subject}", OwnSubject)

	bus, err := p.resolveBus(a, settings)
	if err != nil {
		return err
	}

	cfg := p.Config
	if cfg.Heartbeat <= 0 {
		cfg.Heartbeat = settings.Heartbeat
	}
	cfg.Bus = bus
	cfg.Authorizer = p.authorizer(a)
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	p.hub = broadcast.New(cfg)
	if p.hub.Presence() == nil {
		for _, one := range p.rules {
			if one.member != nil {
				return fmt.Errorf("broadcast: a Presence rule is registered (%s), and %w",
					strings.Join(one.segments, "."), broadcast.ErrNoPresence)
			}
		}
	}

	if err := a.Register(p.hub); err != nil {
		return err
	}
	// The process-wide fallback for broadcast.Publish with a context that
	// belongs to no application; one sharing its process (apptest) only
	// fills an empty slot.
	if !app.SharesProcess(a) {
		broadcast.SetGlobal(p.hub)
	} else {
		broadcast.SwapGlobal(nil, p.hub)
	}

	// Events that opt in with BroadcastOn are published when dispatched,
	// after their listeners. Asked once per event type, so the events that
	// do not opt in pay one cached lookup.
	a.Events().OnType(p.observe)

	if bus == nil {
		slog.Info("broadcast: using the in-process bus — events reach only " +
			"the connections this process holds")
	}

	// Drained when the server starts stopping, not when providers shut down:
	// a provider's Shutdown runs after http.Server.Shutdown, which waits for
	// active requests, and an open stream is an active request for as long as
	// somebody has the page open.
	event.Listen(a, func(context.Context, app.ServerStoppingEvent) error {
		p.drain()
		return nil
	})
	if p.DrainOnSignal {
		p.watchSignals()
	}

	return nil
}

var broadcastableType = reflect.TypeFor[broadcast.Broadcastable]()

// observe answers the event registry's question for one event type: a type
// implementing broadcast.Broadcastable gets the listener that publishes it.
func (p *Provider) observe(t reflect.Type) func(context.Context, any) error {
	if !t.Implements(broadcastableType) {
		return nil
	}
	return p.autoBroadcast
}

// autoBroadcast publishes a dispatched event to the channels it names —
// once the ambient transaction commits, when it is dispatched inside one, so
// a browser told to refetch finds the rows and a rollback tells nobody.
func (p *Provider) autoBroadcast(ctx context.Context, e any) error {
	channels := e.(broadcast.Broadcastable).BroadcastOn()
	if len(channels) == 0 || p.hub == nil {
		return nil
	}
	publish := func(ctx context.Context) error {
		return p.hub.PublishValue(ctx, channels, e)
	}
	if tx, ok := event.TransactionFrom(ctx); ok {
		// A finished transaction refuses the callback; the event then goes
		// now, as it would outside one.
		if err := tx.AfterCommit(publish); err == nil {
			return nil
		}
	}
	return publish(ctx)
}

// resolveBus builds the bus and proves it is reachable.
//
// A bus that implements Pinger is pinged here, so a Redis that was configured
// and is unreachable fails the boot. That is the whole reason this is not a
// plain field: a failure has to be able to stop the process from serving,
// and a value assembled before the container exists has nowhere to report
// one.
func (p *Provider) resolveBus(a app.App, settings *Settings) (broadcast.Bus, error) {
	bus := p.Bus
	if p.BusFor != nil {
		resolved, err := p.BusFor(a)
		if err != nil {
			return nil, fmt.Errorf("broadcast: the bus could not be built: %w", err)
		}
		bus = resolved
	}
	if bus == nil && p.BusFor == nil && settings.Bus == BusRedis {
		redis, err := redisbus.New(redisbus.Config{
			Addr:     settings.Redis.Addr,
			Password: settings.Redis.Password,
			DB:       settings.Redis.DB,
			Prefix:   settings.Redis.Prefix,
			PoolSize: settings.Redis.PoolSize,
		})
		if err != nil {
			return nil, fmt.Errorf("broadcast: the redis bus could not be built: %w", err)
		}
		bus = redis
	}
	if bus == nil {
		return nil, nil
	}

	if pinger, ok := bus.(broadcast.Pinger); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := pinger.Ping(ctx); err != nil {
			return nil, fmt.Errorf("broadcast: the configured bus is "+
				"unreachable, so this process refuses to start rather than "+
				"falling back to an in-process bus that would lose every "+
				"event meant for another replica: %w", err)
		}
	}
	return bus, nil
}

// authorizer turns the registered rules into the hub's Authorizer.
func (p *Provider) authorizer(a app.App) broadcast.Authorizer {
	// Resolved once, by lookup rather than by auth.Get, which panics when
	// nothing is registered. An application with no auth provider — a
	// public dashboard, a test — must not panic on every subscribe, and
	// auth.Check reaches auth.Get internally.
	_, hasAuth := app.Lookup[*auth.Auth](a)
	if !hasAuth {
		slog.Warn("broadcast: no auth provider is registered, so every " +
			"channel rule sees an anonymous visitor")
	}

	return &ruleAuthorizer{app: a, rules: p.rules, hasAuth: hasAuth}
}

// ruleAuthorizer answers the hub from the registered rules: Channel rules
// for private channels, Presence rules for presence channels.
type ruleAuthorizer struct {
	app     app.App
	rules   []rule
	hasAuth bool
}

// context builds the context a rule is handed: a real one, so the rule can
// reach auth, the session and the container. The writer is a discard: a
// rule answers, it does not respond.
func (ra *ruleAuthorizer) context(r *http.Request, channel broadcast.Channel) app.Context {
	c := app.NewContext(ra.app, discardWriter{}, r)
	if ra.hasAuth {
		if err := auth.Check(c); err != nil {
			// Not fatal: a rule may legitimately allow an anonymous
			// subscriber. The rule decides.
			slog.Debug("broadcast: no authenticated user on a subscribe",
				"channel", channel, "error", err)
		}
	}
	return c
}

func (ra *ruleAuthorizer) Authorize(_ context.Context, r *http.Request, channel broadcast.Channel) error {
	c := ra.context(r, channel)
	for _, one := range ra.rules {
		if one.authorize == nil {
			continue
		}
		params, ok := match(one.segments, string(channel))
		if !ok {
			continue
		}
		return one.authorize(c, params)
	}
	// No rule matched. Refused, and refused the same way as "not yours",
	// because a difference between "no such channel" and "not for you" is
	// a channel-enumeration oracle.
	return broadcast.ErrForbidden
}

func (ra *ruleAuthorizer) AuthorizePresence(_ context.Context, r *http.Request, channel broadcast.Channel) (broadcast.Member, error) {
	c := ra.context(r, channel)
	for _, one := range ra.rules {
		if one.member == nil {
			continue
		}
		params, ok := match(one.segments, string(channel))
		if !ok {
			continue
		}
		member, err := one.member(c, params)
		if err != nil {
			return broadcast.Member{}, err
		}
		if member.ID == "" {
			// The signed-in user, unless the rule named somebody: a
			// presence member is a person, and the rule has admitted one.
			subject, ok := auth.UserID(c)
			if !ok || subject == "" {
				return broadcast.Member{}, broadcast.ErrUnauthenticated
			}
			member.ID = subject
		}
		return member, nil
	}
	return broadcast.Member{}, broadcast.ErrForbidden
}

// AddRoutes mounts the endpoints as framework routes.
//
// Framework routes rather than Handle, so the session middleware and the
// application's handler chain run and auth.Check sees a loaded session. A raw
// mount bypasses the chain entirely, which is the queue dashboard's situation
// and the reason it has to build its own context and call its own guard.
func (p *Provider) AddRoutes() app.RouteCallback {
	return func(a app.App) {
		router := a.Router()
		for _, name := range p.Transports {
			switch name {
			case sse.Name:
				router.Get(p.Prefix+"/sse", p.handler(sse.New()))
			case ws.Name:
				router.Get(p.Prefix+"/ws", p.handler(ws.New(
					ws.WithOriginPatterns(p.originPatterns()...))))
			}
		}
		router.Get(p.Prefix+"/stats", p.stats)
	}
}

// originPatterns renders AllowedOrigins for the ws transport.
//
// "*" is dropped rather than passed through: the library refuses it as a
// pattern and says to use its insecure flag instead, so letting it through
// would turn a deliberate configuration into a confusing boot error. Our own
// check above has already allowed the request by then.
func (p *Provider) originPatterns() []string {
	out := make([]string, 0, len(p.origins))
	for _, origin := range p.origins {
		if origin == "*" {
			continue
		}
		out = append(out, originHost(origin))
	}
	return out
}

// originHost reduces an allowlist entry to the form a WebSocket handshake is
// matched against, which is the Origin header's host and not a URL.
//
// This conversion is the function's whole reason to exist. coder/websocket
// runs filepath.Match(pattern, u.Host), so an entry carrying a scheme is
// compared against "example.com" as "https://example.com" and can never
// match — while this package's own checkOrigin accepts either form. Without
// the conversion, an allowlist written the obvious way, by copying APP_URL,
// is accepted by the first check and refused by the second.
//
// That failure is invisible in development: Accept short-circuits when
// Origin's host equals r.Host, so same-origin connections work and nothing
// surfaces until the cross-origin case the field exists for is configured.
//
// A glob is left alone. url.Parse reads "*.example.com" as a path with no
// host, so the scheme test comes first; coder/websocket supports that pattern
// where checkOrigin's exact comparison does not, and the README records the
// asymmetry.
func originHost(origin string) string {
	if !strings.Contains(origin, "://") {
		return strings.TrimSuffix(origin, "/")
	}
	if parsed, err := url.Parse(origin); err == nil && parsed.Host != "" {
		return parsed.Host
	}
	// Unparseable, so forward it verbatim and let the handshake refuse it.
	// Dropping it would widen the allowlist by making the entry disappear.
	return origin
}

// handler authorizes, then accepts, then serves.
func (p *Provider) handler(transport broadcast.Transport) app.Handler {
	return func(c app.Context) error {
		r := c.Request()
		w := c.ResponseWriter()

		if err := checkOrigin(r, p.origins); err != nil {
			slog.Warn("broadcast: a connection was refused on its origin",
				"error", err, "remote", r.RemoteAddr)
			return c.Forbidden(err)
		}

		channels := requestedChannels(r)
		admission, err := p.hub.Admit(r.Context(), r, channels)
		if err != nil {
			// A status, before the transport commits to its protocol. A
			// browser gets almost nothing from a connection that was
			// accepted and then closed, and cannot tell it from a flaky
			// network — so it would reconnect forever.
			switch {
			case errors.Is(err, broadcast.ErrUnauthenticated):
				return c.Unauthorized(err)
			case errors.Is(err, broadcast.ErrForbidden):
				return c.Forbidden(err)
			case errors.Is(err, broadcast.ErrNoChannels):
				http.Error(w, "no channels were requested", http.StatusBadRequest)
				return nil
			case errors.Is(err, broadcast.ErrTooManyChannels),
				errors.Is(err, broadcast.ErrTooManyConnections):
				w.Header().Set("Retry-After", "5")
				http.Error(w, "too many", http.StatusTooManyRequests)
				return nil
			case errors.Is(err, broadcast.ErrClosed):
				w.Header().Set("Retry-After", "1")
				http.Error(w, "shutting down", http.StatusServiceUnavailable)
				return nil
			default:
				return c.InternalServerError(err)
			}
		}

		conn, err := transport.Accept(w, r)
		if err != nil {
			// Accept has written its own status.
			slog.Debug("broadcast: a connection was not accepted", "error", err)
			return nil
		}

		// The stream has begun, so whatever ends it can no longer be a
		// status: returning it would have the framework log a failed request
		// and write a 500 header onto a response that has been streaming,
		// once per disconnect. A client leaving, a failed heartbeat or write,
		// and a shutdown are how every stream ends; the rest is logged here,
		// once, as what it is.
		if err := p.hub.ServeAdmission(r.Context(), conn, r, admission); err != nil {
			if streamEnded(err) {
				slog.Debug("broadcast: a stream ended", "error", err, "remote", r.RemoteAddr)
			} else {
				slog.Error("broadcast: a stream failed", "error", err, "remote", r.RemoteAddr)
			}
		}
		return nil
	}
}

// streamEnded reports whether err is the ordinary end of a stream: the
// client went, the connection broke or timed out, or the hub closed it.
func streamEnded(err error) bool {
	var netErr net.Error
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, broadcast.ErrClosed) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, io.ErrClosedPipe) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.As(err, &netErr)
}

// stats answers with counts and no channel names.
//
// Enumerating the names would publish who is connected and what they are
// watching, which is a privacy leak wearing a diagnostic's clothes.
func (p *Provider) stats(c app.Context) error {
	// Guarded the same way, and for the same reason, as the authorizer.
	if _, hasAuth := app.Lookup[*auth.Auth](c.App()); hasAuth {
		if err := auth.Check(c); err != nil {
			return c.Unauthorized(err)
		}
	}
	stats := p.hub.Stats()
	return c.JSON(app.M{
		"connections":    stats.Connections,
		"sse":            stats.BySSE,
		"websocket":      stats.ByWebSocket,
		"channels":       stats.Channels,
		"frames_sent":    stats.FramesSent,
		"frames_dropped": stats.FramesDropped,
		"publish_errors": stats.PublishErrors,
		"draining":       stats.Draining,
	})
}

// Hub exposes the hub, for a test or a command.
func (p *Provider) Hub() *broadcast.Hub { return p.hub }

// Shutdown drains and releases the bus.
func (p *Provider) Shutdown(ctx context.Context) error {
	if p.hub == nil {
		return nil
	}
	broadcast.SwapGlobal(p.hub, nil)
	if err := p.hub.Drain(ctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return p.hub.Close()
}

func (p *Provider) drain() {
	p.once.Do(func() {
		if p.hub == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := p.hub.Drain(ctx); err != nil {
			slog.Warn("broadcast: draining did not finish", "error", err)
		}
	})
}

func (p *Provider) watchSignals() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-signals
		p.drain()
	}()
}

// init teaches broadcast.Publish how to find a context's application's hub,
// which the root package cannot import the application to do itself.
func init() {
	broadcast.SetContextResolver(func(ctx context.Context) (broadcast.Broadcaster, bool) {
		a, ok := app.FromContext(ctx)
		if !ok {
			return nil, false
		}
		hub, ok := app.Lookup[*broadcast.Hub](a)
		if !ok {
			return nil, true
		}
		return hub, true
	})
}

// Provides declares the hub, so a provider that publishes through it — the
// notify provider's broadcast channel — starts after this one.
func (p *Provider) Provides() []app.Key {
	return []app.Key{app.KeyOf[*broadcast.Hub]()}
}

// Get resolves the broadcaster from the container. This is what
// lemmego/notify's broadcast channel is pointed at.
func Get(a app.App) (broadcast.Broadcaster, bool) {
	hub, ok := app.Lookup[*broadcast.Hub](a)
	if !ok {
		return nil, false
	}
	return hub, true
}

func requestedChannels(r *http.Request) []broadcast.Channel {
	raw := r.URL.Query()["channel"]
	channels := make([]broadcast.Channel, 0, len(raw))
	for _, one := range raw {
		channels = append(channels, broadcast.Channel(one))
	}
	return channels
}

// discardWriter satisfies http.ResponseWriter for a context built only to
// answer a question.
type discardWriter struct{}

func (discardWriter) Header() http.Header         { return http.Header{} }
func (discardWriter) Write(b []byte) (int, error) { return len(b), nil }
func (discardWriter) WriteHeader(int)             {}

// Needs orders broadcasting after auth, which private channels are
// authorised against and which this provider looks up once, at boot.
// Optional: without auth every subscriber is anonymous, and a warning says
// so.
func (p *Provider) Needs() []app.Key {
	return []app.Key{app.KeyOf[*auth.Auth]().Optional()}
}
