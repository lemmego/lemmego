package tasker

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

type Manager struct {
	mu          sync.RWMutex
	driver      atomic.Pointer[driverSlot] // see SwapDriver
	config      ManagerConfig
	workers     map[QueueName]*Pool
	done        chan struct{}
	baseContext func(context.Context) context.Context

	// leaseTimeout is config.LeaseTimeout, readable while pools run.
	leaseTimeout atomic.Int64
}

type ManagerConfig struct {
	DefaultQueue       QueueName
	DefaultMaxAttempts int
	DefaultTimeout     time.Duration
	NodeID             NodeID

	// LeaseTimeout is how long a claimed job stays its worker's without a
	// heartbeat. A worker renews the lease of the job it is running every
	// third of it, so RequeueStale puts back only the jobs of a worker that
	// died or stalled — never a long job whose worker is alive. It must be
	// the timeout the reaper (supervisor.Config.RequeueTimeout) uses, and a
	// supervisor sets it to that when it starts. DefaultLeaseTimeout when
	// not set.
	LeaseTimeout time.Duration

	// LockRetryDelay is how long a job that found its ShouldLock key held
	// waits before it is offered to a worker again. DefaultLockRetryDelay
	// when not set.
	LockRetryDelay time.Duration

	// LegacyKinds writes each dispatched job with its v0.7 kind —
	// fmt.Sprintf("%T"), "*jobs.SendDigest" — instead of the kind its
	// registration gives it. It is for a rolling deploy in which v0.7
	// workers still drain the queue: they know jobs only by that name.
	// Turn it off once every worker runs v0.8. A type whose v0.7 kind
	// another registered type shares is written with its own kind
	// regardless, since v0.7 could not tell the two apart either.
	LegacyKinds bool
}

func DefaultConfig() ManagerConfig {
	return ManagerConfig{
		DefaultQueue:       "default",
		DefaultMaxAttempts: 3,
		DefaultTimeout:     0,
		NodeID:             NodeID(fmt.Sprintf("node-%s", uuid.New().String()[:8])),
		LeaseTimeout:       DefaultLeaseTimeout,
		LockRetryDelay:     DefaultLockRetryDelay,
	}
}

type ManagerOption func(*Manager)

func WithDriver(d Driver) ManagerOption {
	return func(m *Manager) {
		m.driver.Store(&driverSlot{d})
	}
}

// driverSlot holds the manager's driver, so SwapDriver can replace it while
// workers and dispatches read it.
type driverSlot struct{ Driver }

// WithLegacyKinds makes the manager write each job's v0.7 kind; see
// ManagerConfig.LegacyKinds.
func WithLegacyKinds(on bool) ManagerOption {
	return func(m *Manager) {
		m.config.LegacyKinds = on
	}
}

func WithDefaultQueue(name QueueName) ManagerOption {
	return func(m *Manager) {
		m.config.DefaultQueue = name
	}
}

func WithMaxAttempts(n int) ManagerOption {
	return func(m *Manager) {
		m.config.DefaultMaxAttempts = n
	}
}

func WithDefaultTimeout(timeout time.Duration) ManagerOption {
	return func(m *Manager) {
		m.config.DefaultTimeout = timeout
	}
}

// WithLeaseTimeout sets how long a claimed job stays its worker's without a
// heartbeat; see ManagerConfig.LeaseTimeout. Zero or less is ignored.
func WithLeaseTimeout(timeout time.Duration) ManagerOption {
	return func(m *Manager) {
		if timeout > 0 {
			m.config.LeaseTimeout = timeout
		}
	}
}

// WithLockRetryDelay sets how long a job that found its ShouldLock key held
// waits before it is offered again. Zero or less is ignored.
func WithLockRetryDelay(delay time.Duration) ManagerOption {
	return func(m *Manager) {
		if delay > 0 {
			m.config.LockRetryDelay = delay
		}
	}
}

// WithNodeID sets the manager's node identity.
//
// An empty id is ignored rather than applied, and that is the whole point.
// The node id is the owner token for the leader lease, for every
// mutual-exclusion lock and for job claims — so "" is not a weaker identity,
// it is the *same* identity in every process. The compare-and-renew script
// then reads owner == "" as "this is mine" for everybody: every process wins
// the leader lease at once, every process can release every other's locks,
// and the whole deployment shares one heartbeat key, which the first shutdown
// deletes for all of them. After that each survivor's heartbeat fails forever
// with "node not found", because registration only happens at boot.
//
// NewConfiguredManager passes whatever a caller's Config carries, and a
// Config assembled field by field carries "" unless someone remembered this
// one — which is how a real deployment arrived here. DefaultConfig already
// generates a unique id; the fix is to stop overwriting it with nothing.
func WithNodeID(id NodeID) ManagerOption {
	return func(m *Manager) {
		if id == "" {
			return
		}
		m.config.NodeID = id
	}
}

// WithBaseContext sets a function every job's context passes through before
// the job runs: its middleware, its hooks and its Handle all see what it
// returns. It is how lemmego/queue puts the application on a job's context,
// so a job can read its application's configuration with
// app.ConfigFrom(ctx). A nil function is ignored.
func WithBaseContext(fn func(context.Context) context.Context) ManagerOption {
	return func(m *Manager) {
		if fn != nil {
			m.baseContext = fn
		}
	}
}

// jobContext is ctx as a job sees it: through the base context, when one is
// set.
func (m *Manager) jobContext(ctx context.Context) context.Context {
	if m.baseContext == nil {
		return ctx
	}
	if derived := m.baseContext(ctx); derived != nil {
		return derived
	}
	return ctx
}

func NewManager(opts ...ManagerOption) *Manager {
	m := &Manager{
		config:  DefaultConfig(),
		workers: make(map[QueueName]*Pool),
		done:    make(chan struct{}),
	}
	for _, opt := range opts {
		opt(m)
	}
	m.leaseTimeout.Store(int64(m.config.LeaseTimeout))
	return m
}

// SetLeaseTimeout changes how long a claimed job stays its worker's without
// a heartbeat, for the jobs claimed from now on. A supervisor calls it with
// its RequeueTimeout when it starts, so the workers it runs renew their
// leases faster than it reaps them. Zero or less is ignored.
func (m *Manager) SetLeaseTimeout(timeout time.Duration) {
	if timeout > 0 {
		m.leaseTimeout.Store(int64(timeout))
	}
}

// LeaseTimeout is how long a claimed job stays its worker's without a
// heartbeat.
func (m *Manager) LeaseTimeout() time.Duration {
	if timeout := time.Duration(m.leaseTimeout.Load()); timeout > 0 {
		return timeout
	}
	return DefaultLeaseTimeout
}

var globalManager *Manager
var globalMu sync.RWMutex

func SetGlobal(m *Manager) {
	globalMu.Lock()
	defer globalMu.Unlock()
	globalManager = m
}

func Global() *Manager {
	globalMu.RLock()
	defer globalMu.RUnlock()
	return globalManager
}

// SwapGlobal installs m as the process-wide manager only if the installed
// one is old, reporting whether it did. The queue provider uses it so an
// application sharing its process (apptest) neither replaces another's
// manager nor removes one that is not its own.
func SwapGlobal(old, m *Manager) bool {
	globalMu.Lock()
	defer globalMu.Unlock()
	if globalManager != old {
		return false
	}
	globalManager = m
	return true
}

func (m *Manager) Driver() Driver {
	if slot := m.driver.Load(); slot != nil {
		return slot.Driver
	}
	return nil
}

// SwapDriver makes d the manager's driver and returns the one it replaces.
// Every dispatch and every worker poll after it reaches d. It is how a test
// double takes over an application's queue — queuetest.Fake records jobs
// instead of enqueuing them — and puts the real driver back afterwards; the
// production path reads the slot with one atomic load.
func (m *Manager) SwapDriver(d Driver) Driver {
	previous := m.driver.Swap(&driverSlot{d})
	if previous == nil {
		return nil
	}
	return previous.Driver
}

func (m *Manager) Config() ManagerConfig {
	cfg := m.config
	cfg.LeaseTimeout = m.LeaseTimeout()
	return cfg
}

func (m *Manager) Dispatch(ctx context.Context, job Job, opts ...DispatchOpt) (*JobRow, error) {
	row, err := buildJobRow(job, m.config, opts...)
	if err != nil {
		return nil, err
	}
	rows := []*JobRow{row}
	if err := m.enqueue(ctx, rows, func(ctx context.Context) error {
		return m.Driver().Enqueue(ctx, row)
	}); err != nil {
		return nil, err
	}
	return row, nil
}

func (m *Manager) DispatchBatch(ctx context.Context, jobs []Job, opts ...DispatchOpt) ([]*JobRow, error) {
	rows := make([]*JobRow, 0, len(jobs))
	for _, job := range jobs {
		row, err := buildJobRow(job, m.config, opts...)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	if err := m.enqueue(ctx, rows, func(ctx context.Context) error {
		return m.Driver().EnqueueBatch(ctx, rows)
	}); err != nil {
		return nil, err
	}
	return rows, nil
}

// enqueue runs the dispatch middleware around the driver call.
//
// Every enqueue path goes through here — Dispatch, DispatchBatch and Chain —
// because a middleware installed to watch enqueues and missing one of the
// three is worse than no middleware at all: the gap is silent, and a job that
// was never seen being queued looks like a job the worker invented.
//
// The rows are passed before they are sent, so a middleware can write to
// them. That is the point rather than a side effect: Metadata is how a job
// carries the id of the request that queued it, and a hook that only saw the
// outcome could not put it there. Index 0 is outermost, matching the
// execution middleware in pool.go.
func (m *Manager) enqueue(ctx context.Context, rows []*JobRow, send func(context.Context) error) error {
	middlewares := GetDispatchMiddlewares()
	next := send
	for i := len(middlewares) - 1; i >= 0; i-- {
		mw, inner := middlewares[i], next
		next = func(ctx context.Context) error {
			return mw(ctx, rows, inner)
		}
	}
	return next(ctx)
}

func (m *Manager) Chain(ctx context.Context, jobs []Job, opts ...DispatchOpt) ([]*JobRow, error) {
	rows := make([]*JobRow, 0, len(jobs))
	for i, job := range jobs {
		row, err := buildJobRow(job, m.config, opts...)
		if err != nil {
			return nil, err
		}
		if i > 0 {
			metadata := map[string]string{"parent_id": rows[i-1].UUID}
			if row.Metadata == nil {
				row.Metadata = make(map[string]string)
			}
			for k, v := range metadata {
				row.Metadata[k] = v
			}
			row.State = StatePending
		}
		rows = append(rows, row)
	}
	if err := m.enqueue(ctx, rows, func(ctx context.Context) error {
		return m.Driver().EnqueueBatch(ctx, rows)
	}); err != nil {
		return nil, err
	}
	return rows, nil
}

func (m *Manager) Retry(ctx context.Context, id JobID) (*JobRow, error) {
	return m.Driver().Retry(ctx, id)
}

func (m *Manager) RetryBatch(ctx context.Context, ids []JobID) error {
	return m.Driver().RetryBatch(ctx, ids)
}

// Cancel cancels a job that has not started, and releases the lock it was
// queued holding (ReleaseLockWhenDone) — a WithoutOverlapping task's, which
// would otherwise keep the task from running until the lock expired. The
// first-party drivers release it themselves, in Cancel and CancelBatch; this
// covers a driver that does not.
func (m *Manager) Cancel(ctx context.Context, id JobID) (*JobRow, error) {
	driver := m.Driver()
	row, err := driver.Cancel(ctx, id)
	if err != nil {
		return row, err
	}
	releaseRequestedLock(ctx, driver, row, slog.Default())
	return row, nil
}

func (m *Manager) CancelBatch(ctx context.Context, ids []JobID) error {
	return m.Driver().CancelBatch(ctx, ids)
}

func (m *Manager) GetJob(ctx context.Context, id JobID) (*JobRow, error) {
	return m.Driver().GetByID(ctx, id)
}

func (m *Manager) QueryJobs(ctx context.Context, filter JobFilter) ([]*JobRow, int64, error) {
	return m.Driver().QueryJobs(ctx, filter)
}

func (m *Manager) QueueStats(ctx context.Context, queue QueueName) (*QueueStats, error) {
	return m.Driver().QueueStats(ctx, queue)
}

func (m *Manager) GlobalStats(ctx context.Context) (*GlobalStats, error) {
	return m.Driver().GlobalStats(ctx)
}

func (m *Manager) JobStats(ctx context.Context, kind string) (*JobTypeStats, error) {
	return m.Driver().JobStats(ctx, kind)
}

func (m *Manager) Work(ctx context.Context, queue QueueName, concurrency int) error {
	pool := NewPool(m, queue, concurrency)
	m.mu.Lock()
	m.workers[queue] = pool
	m.mu.Unlock()
	return pool.Start(ctx)
}

func (m *Manager) Stop(ctx context.Context) error {
	close(m.done)
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, pool := range m.workers {
		if err := pool.Stop(ctx); err != nil {
			return err
		}
	}
	return nil
}

func buildJobRow(job Job, cfg ManagerConfig, opts ...DispatchOpt) (*JobRow, error) {
	kind, err := dispatchKind(job, cfg.LegacyKinds)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(job)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal job payload: %w", err)
	}

	dOpts := &dispatchOptions{}
	for _, opt := range opts {
		opt(dOpts)
	}

	queue := cfg.DefaultQueue
	if dOpts.queue != "" {
		queue = dOpts.queue
	}
	if q, ok := job.(ShouldQueue); ok && dOpts.queue == "" {
		queue = q.Queue()
	}

	maxAttempts := cfg.DefaultMaxAttempts
	if r, ok := job.(ShouldRetry); ok {
		maxAttempts = r.MaxAttempts()
	}

	// One reading for both, so ScheduledAt-CreatedAt is exactly the delay.
	now := time.Now()
	scheduledAt := now
	if dOpts.delay > 0 {
		scheduledAt = scheduledAt.Add(dOpts.delay)
	} else if d, ok := job.(ShouldDelay); ok {
		scheduledAt = scheduledAt.Add(d.Delay())
	}

	var tags []string
	if dOpts.tags != nil {
		tags = dOpts.tags
	} else if t, ok := job.(ShouldTag); ok {
		tags = t.Tags()
	}

	state := StateAvailable
	if scheduledAt.After(now) {
		state = StateScheduled
	}

	var batchID string
	if dOpts.batchID != "" {
		batchID = dOpts.batchID
	} else if b, ok := job.(ShouldBatch); ok {
		batchID = b.BatchID()
	}

	timeout := cfg.DefaultTimeout
	if t, ok := job.(ShouldTimeout); ok {
		timeout = t.Timeout()
	}

	return &JobRow{
		UUID:        uuid.New().String(),
		Queue:       queue,
		Kind:        kind,
		Payload:     payload,
		State:       state,
		Priority:    dOpts.priority,
		Attempt:     0,
		MaxAttempts: maxAttempts,
		Tags:        tags,
		ScheduledAt: scheduledAt,
		CreatedAt:   now,
		BatchID:     batchID,
		Timeout:     timeout,
		Metadata:    dOpts.metadata,
	}, nil
}
