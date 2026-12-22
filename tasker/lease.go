package tasker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// DefaultLeaseTimeout is how long a claimed job stays its worker's without a
// heartbeat, when nothing configures it. TASKER_REQUEUE_SEC sets it in a
// Lemmego application.
const DefaultLeaseTimeout = 60 * time.Second

// DefaultLockRetryDelay is how long a job whose ShouldLock key another job
// holds waits before it is offered to a worker again, when nothing
// configures it.
const DefaultLockRetryDelay = 5 * time.Second

// ackTimeout bounds one renewal, acknowledgement, lock renewal or release.
const ackTimeout = 10 * time.Second

var (
	// ErrLeaseLost is the cause a job's context is cancelled with when its
	// worker no longer holds it: the lease expired and the job was put back
	// on the queue, and possibly claimed by another worker. The run's outcome
	// is not recorded, because the job is no longer this run's to finish.
	ErrLeaseLost = errors.New("tasker: the job's lease was lost; another worker may be running it")

	// ErrLockLost is the cause a job's context is cancelled with when the
	// ShouldLock lock it was running under is held by someone else.
	ErrLockLost = errors.New("tasker: the job's ShouldLock lock is held by another run")

	// ErrLeaseExpired is recorded on a job RequeueStale fails: its worker
	// stopped renewing the lease of the job's last attempt.
	ErrLeaseExpired = errors.New("lease expired")
)

// LeaseExpiredError is the error RequeueStale records on a job it fails
// because the worker running its last attempt stopped renewing the lease for
// timeout.
func LeaseExpiredError(timeout time.Duration) error {
	return fmt.Errorf("%w: the worker running this attempt stopped renewing it for %s, so it died or stalled", ErrLeaseExpired, timeout)
}

// Lease is one claim of a job: the attempt a node was handed.
//
// It is the fencing token for everything the worker does with the job
// afterwards. A claim always increments the attempt and records the node, so
// a lease names exactly one claim — and a run that outlived its lease (its
// worker stalled, the job was put back and claimed again) holds a lease that
// no longer matches, and cannot renew, complete, fail or retry the job its
// successor is running.
type Lease struct {
	JobID   JobID
	NodeID  NodeID
	Attempt int
}

// LeaseOf is the lease a claimed row was handed under.
func LeaseOf(row *JobRow) Lease {
	return Lease{JobID: row.ID, NodeID: row.NodeID, Attempt: row.Attempt}
}

// Owner is the lease as a lock owner: distinct for every claim, so two
// workers in one process never share a lock, and a lock taken by a run that
// lost its lease is not the next run's.
func (l Lease) Owner() NodeID {
	return NodeID(fmt.Sprintf("%s/job-%d/attempt-%d", l.NodeID, l.JobID, l.Attempt))
}

// LeaseDriver is a Driver that keeps a claimed job its worker's only while
// the worker says it is alive, and refuses an outcome from a run that is no
// longer the job's current one. Both bundled drivers implement it; a driver
// that does not falls back to RequeueStale's timeout from the claim, and to
// unfenced acknowledgements.
//
// Each method answers ErrJobNotClaimed when the job is no longer running
// under lease.
type LeaseDriver interface {
	Driver

	// RenewLease records that the worker holding lease is still running the
	// job. RequeueStale puts a job back only once it has gone its timeout
	// without one.
	RenewLease(ctx context.Context, lease Lease) error

	// CompleteLeased, FailLeased and ScheduleRetryLeased are Complete, Fail
	// and ScheduleRetry fenced by lease.
	CompleteLeased(ctx context.Context, lease Lease, output []byte) error
	FailLeased(ctx context.Context, lease Lease, err error) error
	ScheduleRetryLeased(ctx context.Context, lease Lease, err error, scheduledAt time.Time) error

	// ReleaseLeased puts the job back to run at scheduledAt without counting
	// the attempt or recording an error: the job did not run. It is how a job
	// whose ShouldLock key is held waits its turn.
	ReleaseLeased(ctx context.Context, lease Lease, scheduledAt time.Time) error
}

// leaseKeeper renews one running job's lease, and any lock it took, until
// the job returns.
//
// It stops trusting the lease on its own as well: once a full lease timeout
// passes without a successful renewal, a reaper may already have put the job
// back, so the run is cancelled even though nothing said so. That is what
// keeps a worker cut off from the store from finishing a job somebody else is
// now running.
type leaseKeeper struct {
	driver  LeaseDriver
	lease   Lease
	timeout time.Duration
	cancel  context.CancelCauseFunc
	logger  *slog.Logger

	mu       sync.Mutex
	lost     error
	renewed  time.Time
	interval time.Duration

	// locksMu is held across a whole round of lock renewals, so a lock
	// released while a round is in flight is not renewed — renewing takes a
	// lock nobody holds — after its release.
	locksMu sync.Mutex
	locks   map[string]heldLock

	stop     chan struct{}
	stopOnce sync.Once
	wake     chan struct{}
	done     chan struct{}
}

type heldLock struct {
	owner NodeID
	ttl   time.Duration
}

func newLeaseKeeper(driver LeaseDriver, lease Lease, timeout time.Duration, cancel context.CancelCauseFunc, logger *slog.Logger) *leaseKeeper {
	if timeout <= 0 {
		timeout = DefaultLeaseTimeout
	}
	return &leaseKeeper{
		driver:   driver,
		lease:    lease,
		timeout:  timeout,
		interval: heartbeatInterval(timeout),
		cancel:   cancel,
		logger:   logger,
		locks:    map[string]heldLock{},
		renewed:  time.Now(),
		stop:     make(chan struct{}),
		wake:     make(chan struct{}, 1),
		done:     make(chan struct{}),
	}
}

// heartbeatInterval is a third of the shortest lifetime being kept alive, so
// two renewals can fail in a row before anything expires.
func heartbeatInterval(lifetime time.Duration) time.Duration {
	interval := lifetime / 3
	if interval < time.Millisecond {
		interval = time.Millisecond
	}
	return interval
}

func (k *leaseKeeper) start(ctx context.Context) {
	go k.run(context.WithoutCancel(ctx))
}

func (k *leaseKeeper) run(ctx context.Context) {
	defer close(k.done)
	for {
		k.mu.Lock()
		interval := k.interval
		k.mu.Unlock()
		timer := time.NewTimer(interval)
		select {
		case <-k.stop:
			timer.Stop()
			return
		case <-k.wake:
			// A lock shorter than the lease was taken: start counting
			// from its interval rather than the one already running.
			timer.Stop()
			continue
		case <-timer.C:
		}
		if !k.beat(ctx) {
			return
		}
	}
}

// beat renews the lease and every held lock once, reporting whether the run
// still holds the job. A lock another run took stops the job but not the
// renewals.
func (k *leaseKeeper) beat(ctx context.Context) bool {
	callCtx, cancel := context.WithTimeout(ctx, ackTimeout)
	defer cancel()

	err := k.driver.RenewLease(callCtx, k.lease)
	switch {
	case errors.Is(err, ErrJobNotClaimed), errors.Is(err, ErrJobNotFound):
		k.lose(ErrLeaseLost)
		return false
	case err != nil:
		k.mu.Lock()
		silent := time.Since(k.renewed)
		k.mu.Unlock()
		k.logger.Warn("tasker: could not renew a running job's lease", "error", err, "since_last_renewal", silent)
		if silent >= k.timeout {
			k.lose(ErrLeaseLost)
			return false
		}
		return true
	}

	k.mu.Lock()
	k.renewed = time.Now()
	k.mu.Unlock()

	k.locksMu.Lock()
	defer k.locksMu.Unlock()
	for key, lock := range k.locks {
		held, err := k.driver.AcquireLock(callCtx, key, lock.owner, lock.ttl)
		if err != nil {
			k.logger.Warn("tasker: could not renew a running job's lock", "lock", key, "error", err)
			continue
		}
		if !held {
			// Another run took the key after it expired. This run is
			// stopped, but it still holds the job, so its lease is kept
			// renewed until it returns: a job slow to notice must not be
			// reaped and started again on top of itself.
			delete(k.locks, key)
			k.logger.Warn("tasker: stopping a job whose lock another run took", "lock", key,
				"attempt", k.lease.Attempt, "node", k.lease.NodeID)
			k.cancel(ErrLockLost)
		}
	}
	return true
}

func (k *leaseKeeper) lose(cause error) {
	k.mu.Lock()
	if k.lost == nil {
		k.lost = cause
	}
	k.mu.Unlock()
	k.logger.Warn("tasker: stopping a job this worker no longer holds", "cause", cause,
		"attempt", k.lease.Attempt, "node", k.lease.NodeID)
	k.cancel(cause)
}

// hold renews key with the lease from now on, and beats at least three times
// within its ttl.
func (k *leaseKeeper) hold(key string, owner NodeID, ttl time.Duration) {
	k.locksMu.Lock()
	k.locks[key] = heldLock{owner: owner, ttl: ttl}
	k.locksMu.Unlock()

	k.mu.Lock()
	defer k.mu.Unlock()
	if interval := heartbeatInterval(ttl); interval < k.interval {
		k.interval = interval
		select {
		case k.wake <- struct{}{}:
		default:
		}
	}
}

// unhold stops renewing key, waiting out a renewal already in flight.
func (k *leaseKeeper) unhold(key string) {
	k.locksMu.Lock()
	defer k.locksMu.Unlock()
	delete(k.locks, key)
}

// finish stops renewing and reports ErrLeaseLost if the run lost the job.
// It may be called more than once.
func (k *leaseKeeper) finish() error {
	k.stopOnce.Do(func() { close(k.stop) })
	<-k.done
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.lost
}
