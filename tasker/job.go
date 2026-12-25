package tasker

import (
	"context"
	"time"
)

type Job interface {
	Handle(ctx context.Context) error
}

type ShouldQueue interface {
	Queue() QueueName
}

type ShouldDelay interface {
	Delay() time.Duration
}

type ShouldRetry interface {
	MaxAttempts() int
}

type ShouldRetryWithBackoff interface {
	ShouldRetry
	RetryBackoff() BackoffConfig
}

type ShouldRetryUntil interface {
	RetryUntil() time.Time
}

type ShouldFail interface {
	Failed(ctx context.Context, payload []byte, err error) error
}

type ShouldTag interface {
	Tags() []string
}

type ShouldBatch interface {
	BatchID() string
}

// ShouldLock keeps jobs from running at the same time as another job with the
// same LockKey, wherever they run. A worker takes the key before the job's
// middleware, hooks and Handle, and releases it when they return, panic
// included.
//
// A job that finds its key held does not run: it goes back on the queue and
// is offered again after the manager's LockRetryDelay (5s by default),
// without its attempt counting and without an error recorded — a job allowed
// one attempt waits its turn rather than failing for having waited. Nothing
// is dropped.
//
// LockTimeout is how long the lock outlives a worker that died holding it.
// It is renewed with the job's lease while the job runs, so a job longer than
// LockTimeout keeps it. Zero or less means the lease timeout. An empty
// LockKey takes no lock.
type ShouldLock interface {
	LockKey() string
	LockTimeout() time.Duration
}

type ShouldTimeout interface {
	Timeout() time.Duration
}

type ShouldMiddleware interface {
	Middleware() []JobMiddleware
}

type BeforeHandleHook interface {
	BeforeHandle(ctx context.Context) error
}

type AfterHandleHook interface {
	AfterHandle(ctx context.Context) error
}

type BeforeRetryHook interface {
	BeforeRetry(ctx context.Context, attempt int, err error) error
}

type BackoffStrategy string

const (
	BackoffExponential BackoffStrategy = "exponential"
	BackoffFibonacci   BackoffStrategy = "fibonacci"
	BackoffFixed       BackoffStrategy = "fixed"
)

type BackoffConfig struct {
	Strategy BackoffStrategy `json:"strategy"`
	Base     time.Duration   `json:"base"`
	MaxDelay time.Duration   `json:"max_delay"`
}

func DefaultBackoff() BackoffConfig {
	return BackoffConfig{
		Strategy: BackoffExponential,
		Base:     2 * time.Second,
		MaxDelay: 24 * time.Hour,
	}
}

func FibonacciBackoff() BackoffConfig {
	return BackoffConfig{
		Strategy: BackoffFibonacci,
		Base:     1 * time.Second,
		MaxDelay: 24 * time.Hour,
	}
}

type DispatchOpt func(*dispatchOptions)

type dispatchOptions struct {
	queue    QueueName
	delay    time.Duration
	priority int
	batchID  string
	tags     []string
	metadata map[string]string
}

func OnQueue(name QueueName) DispatchOpt {
	return func(o *dispatchOptions) {
		o.queue = name
	}
}

func WithDelay(d time.Duration) DispatchOpt {
	return func(o *dispatchOptions) {
		o.delay = d
	}
}

func WithPriority(p int) DispatchOpt {
	return func(o *dispatchOptions) {
		o.priority = p
	}
}

func WithBatchID(id string) DispatchOpt {
	return func(o *dispatchOptions) {
		o.batchID = id
	}
}

func WithTags(tags ...string) DispatchOpt {
	return func(o *dispatchOptions) {
		o.tags = tags
	}
}

func WithMetadata(k, v string) DispatchOpt {
	return func(o *dispatchOptions) {
		if o.metadata == nil {
			o.metadata = make(map[string]string)
		}
		o.metadata[k] = v
	}
}

// Metadata keys ReleaseLockWhenDone writes.
const (
	MetaReleaseLock      = "tasker.release_lock"
	MetaReleaseLockOwner = "tasker.release_lock_owner"
)

// LockToRelease is the lock a job was queued holding (ReleaseLockWhenDone)
// and its owner, or ok false for a job queued without one. A driver that
// finishes a job no worker will — a cancel, a last attempt reaped after its
// worker died — releases it, as the worker would have.
func LockToRelease(job *JobRow) (key string, owner NodeID, ok bool) {
	if job == nil {
		return "", "", false
	}
	key = job.Metadata[MetaReleaseLock]
	if key == "" {
		return "", "", false
	}
	return key, NodeID(job.Metadata[MetaReleaseLockOwner]), true
}

// ReleaseLockWhenDone has the worker that finishes the job release the
// driver lock key held by owner — once the job completes or fails for good,
// not after an attempt that will be retried. The lock was taken by whoever
// queued the job, through Driver.AcquireLock; it keeps its own expiry, which
// is what frees it if the job is cancelled or lost.
//
// The scheduler's WithoutOverlapping uses it, so a queued job holds its
// overlap lock from its dispatch until a worker is done with it.
func ReleaseLockWhenDone(key string, owner NodeID) DispatchOpt {
	return func(o *dispatchOptions) {
		if o.metadata == nil {
			o.metadata = make(map[string]string)
		}
		o.metadata[MetaReleaseLock] = key
		o.metadata[MetaReleaseLockOwner] = string(owner)
	}
}

type JobMiddleware func(ctx context.Context, job Job, payload []byte, next func(ctx context.Context) error) error

// DispatchMiddleware wraps an enqueue, the way JobMiddleware wraps an
// execution.
//
// Until this existed, enqueue was not observable at all: AddGlobalMiddleware
// sees a job run, so a job that was queued and never picked up was
// indistinguishable from a job nobody queued — which is the difference
// between "no worker is running" and "the dispatch call is not being
// reached", and the most common question asked about a queue.
//
// The rows are handed over before they are sent, and writing to them is
// allowed. Metadata is how a job carries the id of the request that queued
// it, which is what makes an enqueue and its execution in another process
// the same story; a hook that only reported the outcome could not put it
// there.
//
// Returning an error without calling next refuses the enqueue, and the error
// reaches the caller of Dispatch. That is real power, so it is written down:
// a middleware meant only to watch must call next and return its error
// unchanged.
type DispatchMiddleware func(ctx context.Context, rows []*JobRow, next func(ctx context.Context) error) error
