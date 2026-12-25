package mail

import (
	"errors"
	"fmt"
	"sync/atomic"

	"lemmego.org/app"
	"lemmego.org/tasker"
	"lemmego.org/tasker/queue"
)

// JobName is the registry key for queued mail.
//
// It is the job's v0.7 kind, fmt.Sprintf("%T"), kept on purpose: a type
// registered with queue.RegisterJob is dispatched with the name it was
// registered under, so queued mail keeps one kind across the upgrade and a
// v0.7 worker draining the queue during a rolling deploy still sends what a
// v0.8 process queues.
var JobName = fmt.Sprintf("%T", &sendJob{})

// Mailer builds and sends mailables.
type Mailer struct {
	transport Transport
	renderer  Renderer
	from      Address
	locale    func(Context) string

	// intercept, when set, receives every message in place of the transport
	// and the queue. See Intercept.
	intercept atomic.Pointer[Interceptor]
}

// Outgoing is one message handed to a mailer: the Mailable it was built from
// (nil for SendMessage and QueueMessage), the message as the transport would
// receive it — sender, Message-ID and validation applied — and whether it was
// queued rather than sent.
type Outgoing struct {
	Mailable Mailable
	Message  *Message
	Queued   bool
}

// Interceptor receives a message in place of the transport and the queue.
type Interceptor func(ctx Context, out Outgoing) error

// Intercept hands every message this mailer sends or queues to fn instead of
// the transport or the queue, until the returned restore is called. Building,
// the sender, the Message-ID and validation all happen as before, so what fn
// receives is exactly what would have left. It is how mailtest.Fake records
// mail in a test, and it costs a mailer with nothing installed one atomic
// load per message.
func (m *Mailer) Intercept(fn Interceptor) (restore func()) {
	var next *Interceptor
	if fn != nil {
		next = &fn
	}
	previous := m.intercept.Swap(next)
	return func() { m.intercept.Store(previous) }
}

// diverted reports whether an interceptor took the message, and its answer.
func (m *Mailer) diverted(ctx Context, out Outgoing) (bool, error) {
	fn := m.intercept.Load()
	if fn == nil {
		return false, nil
	}
	return true, (*fn)(ctx, out)
}

// Option configures a Mailer.
type Option func(*Mailer)

// WithLocale tells the mailer how to find the language a message should be
// written in.
//
// The signature is func(context.Context) string and nothing more, which is
// what keeps this module free of any translator: i18n.LocaleOf satisfies it
// structurally, and mail never learns what a locale is beyond "the name of a
// directory under the templates directory". An empty answer means nobody
// expressed a preference, which is not the same as preferring the default —
// so nothing is looked up and no stat is wasted.
//
// It is read on the calling goroutine, inside Send and Queue, which is the
// only place it can be: Queue renders eagerly and enqueues a self-contained
// Message, so a worker has no context, no catalogue and nothing to resolve.
// Resolving a locale in a job handler is the mistake this forecloses.
func WithLocale(f func(Context) string) Option {
	return func(m *Mailer) { m.locale = f }
}

// New returns a Mailer. Most applications get one from Provider.
func New(transport Transport, renderer Renderer, from Address, opts ...Option) *Mailer {
	m := &Mailer{transport: transport, renderer: renderer, from: from}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// Send builds the mailable and delivers it on the calling goroutine.
//
// Prefer Queue for anything triggered by a request. An SMTP conversation is
// several round trips to someone else's server, and a relay having a slow
// minute should not become a slow minute for the person who just signed up.
func (m *Mailer) Send(ctx Context, mb Mailable) error {
	message, err := m.build(ctx, mb)
	if err != nil {
		return err
	}
	if ok, err := m.diverted(ctx, Outgoing{Mailable: mb, Message: message}); ok {
		return err
	}
	return m.transport.Send(ctx, message)
}

// SendMessage delivers an already-built message.
func (m *Mailer) SendMessage(ctx Context, message *Message) error {
	if err := m.prepare(message); err != nil {
		return err
	}
	if ok, err := m.diverted(ctx, Outgoing{Message: message}); ok {
		return err
	}
	return m.transport.Send(ctx, message)
}

// Prepare builds a mailable into the message Send or Queue would deliver —
// sender applied, Message-ID assigned, validated — without delivering it.
//
// It exists for the application that needs to know what it is about to send:
// to store the Message-ID beside the order it confirms, so that a bounce
// webhook naming that id can be traced back. Deliver the result with
// SendMessage or QueueMessage.
func (m *Mailer) Prepare(ctx Context, mb Mailable) (*Message, error) {
	return m.build(ctx, mb)
}

// QueueMessage enqueues an already-built message.
func (m *Mailer) QueueMessage(ctx Context, message *Message, opts ...tasker.DispatchOpt) error {
	if err := m.prepare(message); err != nil {
		return err
	}
	if ok, err := m.diverted(ctx, Outgoing{Message: message, Queued: true}); ok {
		return err
	}
	_, err := queue.Dispatch(ctx, &sendJob{Message: message}, opts...)
	return err
}

// Queue builds the mailable now and enqueues the rendered message.
//
// Building eagerly is a deliberate trade. The job payload is a self-contained
// Message, so the worker needs none of the application's types and there is no
// registry mapping a job name back to a Mailable — which is the part of a
// queued-mail design that usually rots. The cost is that a message queued
// before an edit carries the pre-edit content; for transactional mail that is
// what you want anyway, since the email should say what was true when it was
// triggered.
//
// It also means a template error surfaces in the request that caused it,
// where someone can see it, instead of in a worker log an hour later.
func (m *Mailer) Queue(ctx Context, mb Mailable, opts ...tasker.DispatchOpt) error {
	message, err := m.build(ctx, mb)
	if err != nil {
		return err
	}
	if ok, err := m.diverted(ctx, Outgoing{Mailable: mb, Message: message, Queued: true}); ok {
		return err
	}
	_, err = queue.Dispatch(ctx, &sendJob{Message: message}, opts...)
	return err
}

func (m *Mailer) build(ctx Context, mb Mailable) (*Message, error) {
	if mb == nil {
		return nil, errors.New("mail: nil mailable")
	}
	message, err := mb.Build(ctx, m.rendererFor(ctx))
	if err != nil {
		return nil, err
	}
	if message == nil {
		return nil, fmt.Errorf("mail: %T built a nil message", mb)
	}
	if err := m.prepare(message); err != nil {
		return nil, err
	}
	return message, nil
}

// rendererFor binds this send's language to the renderer the Mailable gets.
//
// The Mailable is handed a plain Renderer and keeps calling Render with a
// template name, exactly as before — which matters more than it looks:
// several mailables in this repository's own consumer discard the context
// they are given, so a design that expected a Build to read the locale itself
// would have translated some bodies and silently not others.
func (m *Mailer) rendererFor(ctx Context) Renderer {
	if m.locale == nil {
		return m.renderer
	}
	return renderIn(m.renderer, m.locale(ctx))
}

// prepare readies a message for any transport: the default sender, then a
// Message-ID, then validation.
//
// The id is assigned here, on the process that built the message, rather
// than by the transport on the worker: a queued message's id is then known
// the moment Queue returns, and it is the same id on every retry, so a
// relay or a recipient that sees two attempts can tell they are one message.
func (m *Mailer) prepare(message *Message) error {
	if message == nil {
		return ErrNoBody
	}
	if message.From.Email == "" {
		message.From = m.from
	}
	if err := message.Validate(); err != nil {
		return err
	}
	message.EnsureMessageID()
	return nil
}

// Transport returns the configured transport, so a test can assert against a
// recorder without reaching into the container twice.
func (m *Mailer) Transport() Transport { return m.transport }

// sendJob carries a rendered message to a worker.
//
// tasker keys the registry on the job's Go type string, so this is registered
// under JobName — which is that string, not a name of our choosing.
type sendJob struct {
	Message *Message `json:"message"`
}

var _ tasker.BeforeRetryHook = (*sendJob)(nil)

// Handle delivers the message through the mailer of the application the
// job's context carries — the worker's own, which the queue puts there —
// rather than one captured at dispatch time: a worker is a different process
// from the one that queued the job, so there is nothing to capture.
func (j *sendJob) Handle(ctx Context) error {
	mailer := mailerFor(ctx)
	if mailer == nil {
		return ErrNoMailer
	}
	if j.Message == nil {
		return ErrNoBody
	}
	return mailer.transport.Send(ctx, j.Message)
}

// BeforeRetry fails the job instead of retrying it when the failure is
// permanent: a mailbox that does not exist, or a message that is invalid.
//
// tasker asks before every retry, and an error from here fails the job at
// once. Without it a dead address is knocked on until the attempts run out,
// each knock another refusal recorded against the sender.
func (j *sendJob) BeforeRetry(_ Context, _ int, err error) error {
	if IsPermanent(err) {
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------
// Package facade
//
// A package-level mailer matches cache and queue, so a service can send
// without threading a *Mailer through every constructor. Like theirs, it is
// the mailer of the application the context carries first, and the
// process-wide one only for a context that carries none — so two
// applications in one process, such as two tests in parallel, each send
// through their own.

var global atomic.Pointer[Mailer]

// SetGlobal installs the process-wide mailer the package functions fall back
// to. Provider calls it.
func SetGlobal(m *Mailer) { global.Store(m) }

// Global returns the installed process-wide mailer, so a test can save and
// restore it.
func Global() *Mailer { return global.Load() }

// From returns the mailer Send and Queue use for ctx: the mailer of the
// application ctx carries, or the process-wide one for a context that
// carries no application. Nil when there is none — including when ctx's
// application has no mailer, which never borrows another application's.
func From(ctx Context) *Mailer {
	if ctx != nil {
		if a, ok := app.FromContext(ctx); ok {
			m, _ := app.Lookup[*Mailer](a)
			return m
		}
	}
	return Global()
}

func mailerFor(ctx Context) *Mailer { return From(ctx) }

// Send builds and delivers a mailable on the calling goroutine, through the
// mailer of the application ctx carries (see From).
func Send(ctx Context, mb Mailable) error {
	m := mailerFor(ctx)
	if m == nil {
		return ErrNoMailer
	}
	return m.Send(ctx, mb)
}

// Queue builds a mailable and enqueues it, through the mailer of the
// application ctx carries (see From).
func Queue(ctx Context, mb Mailable, opts ...tasker.DispatchOpt) error {
	m := mailerFor(ctx)
	if m == nil {
		return ErrNoMailer
	}
	return m.Queue(ctx, mb, opts...)
}

// Get returns the application's mailer.
func Get(a app.App) (*Mailer, bool) { return app.Lookup[*Mailer](a) }
