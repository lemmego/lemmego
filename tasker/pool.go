package tasker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

type Pool struct {
	mu         sync.Mutex
	manager    *Manager
	queue      QueueName
	maxWorkers int
	workers    []*worker
	running    bool
	stop       chan struct{}
	stopped    chan struct{}
}

func NewPool(mgr *Manager, queue QueueName, maxWorkers int) *Pool {
	return &Pool{
		manager:    mgr,
		queue:      queue,
		maxWorkers: maxWorkers,
		stop:       make(chan struct{}),
		stopped:    make(chan struct{}),
	}
}

func (p *Pool) Start(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.running {
		return fmt.Errorf("pool already running for queue %s", p.queue)
	}

	p.stop = make(chan struct{})
	p.stopped = make(chan struct{})
	p.running = true
	p.workers = make([]*worker, 0, p.maxWorkers)

	for i := 0; i < p.maxWorkers; i++ {
		w := newWorker(
			fmt.Sprintf("%s-%s-%d", p.manager.config.NodeID, p.queue, i),
			p.manager, p.queue,
		)
		w.start(ctx)
		p.workers = append(p.workers, w)
	}

	slog.Info("worker pool started",
		"queue", p.queue,
		"workers", p.maxWorkers,
		"node", p.manager.config.NodeID,
	)

	go p.watch(p.stop, p.workers)

	return nil
}

func (p *Pool) Stop(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.running {
		return nil
	}

	p.running = false
	close(p.stop)

	var wg sync.WaitGroup
	for _, w := range p.workers {
		wg.Add(1)
		go func(wrk *worker) {
			defer wg.Done()
			wrk.stop()
			wrk.wait()
		}(w)
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		close(p.stopped)
	case <-ctx.Done():
		return ctx.Err()
	}

	return nil
}

func (p *Pool) Scale(target int) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if target < 1 {
		target = 1
	}

	current := len(p.workers)

	if target > current {
		for i := current; i < target; i++ {
			w := newWorker(
				fmt.Sprintf("%s-%s-%d", p.manager.config.NodeID, p.queue, i),
				p.manager, p.queue,
			)
			w.start(context.Background())
			p.workers = append(p.workers, w)
		}
	} else if target < current {
		toRemove := p.workers[target:]
		p.workers = p.workers[:target]

		go func() {
			var wg sync.WaitGroup
			for _, wrk := range toRemove {
				wg.Add(1)
				go func(w *worker) {
					defer wg.Done()
					w.stop()
					w.wait()
				}(wrk)
			}
			wg.Wait()
		}()
	}

	return nil
}

func (p *Pool) WorkerCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.workers)
}

func (p *Pool) Queue() QueueName {
	return p.queue
}

func (p *Pool) watch(stop <-chan struct{}, workers []*worker) {
	<-stop
	for _, w := range workers {
		w.stop()
	}
}

type worker struct {
	id      string
	manager *Manager
	queue   QueueName
	active  chan struct{}
	done    chan struct{}
	once    sync.Once

	// exited is closed when run returns, after the job it was running has
	// been recorded.
	exited chan struct{}
}

func newWorker(id string, mgr *Manager, queue QueueName) *worker {
	return &worker{
		id:      id,
		manager: mgr,
		queue:   queue,
		active:  make(chan struct{}, 1),
		done:    make(chan struct{}),
		exited:  make(chan struct{}),
	}
}

func (w *worker) start(ctx context.Context) {
	go w.run(ctx)
}

func (w *worker) stop() {
	w.once.Do(func() {
		close(w.done)
	})
}

// wait blocks until the worker has stopped: the job it was running, if any,
// has returned and its outcome is recorded. It used to return as soon as the
// worker was told to stop, so a pool reported itself stopped while a job's
// outcome was still being written — and a job whose outcome never arrived
// stayed running until its lease expired, then ran again.
func (w *worker) wait() {
	<-w.exited
}

func (w *worker) run(ctx context.Context) {
	defer close(w.exited)
	slog.Debug("worker started", "id", w.id, "queue", w.queue)

loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-w.done:
			break loop
		default:
		}

		jobs, err := w.manager.Driver().Claim(ctx, w.queue, w.manager.config.NodeID, 1)
		if err != nil {
			slog.Error("worker claim failed", "id", w.id, "error", err)
			time.Sleep(1 * time.Second)
			continue
		}

		if len(jobs) == 0 {
			select {
			case <-ctx.Done():
				break loop
			case <-w.done:
				break loop
			case <-time.After(500 * time.Millisecond):
			}
			continue
		}

		w.active <- struct{}{}
		w.execute(ctx, jobs[0])
		<-w.active
	}

	slog.Debug("worker stopped", "id", w.id, "queue", w.queue)
	w.once.Do(func() {
		close(w.done)
	})
}

type execResult struct {
	state   State
	output  []byte
	err     error
	backoff time.Duration

	// released is a job that did not run because another job holds its
	// ShouldLock key. It goes back on the queue after backoff without its
	// attempt counting.
	released bool
}

func (w *worker) execute(ctx context.Context, job *JobRow) {
	logger := slog.With("job_id", job.ID, "kind", job.Kind, "queue", job.Queue)

	// Through the manager's base context first, so the job — and its failed
	// hook — runs on a context that knows which application it belongs to.
	ctx = w.manager.jobContext(ctx)

	lease := LeaseOf(job)
	if lease.NodeID == "" {
		lease.NodeID = w.manager.config.NodeID
	}
	leaser, _ := w.manager.Driver().(LeaseDriver)

	// The run's own context, cancelled when the worker finds it no longer
	// holds the job, so the job stops instead of finishing work another
	// worker has been given.
	runCtx, cancelRun := context.WithCancelCause(ctx)
	defer cancelRun(nil)

	// The lease is renewed from the moment the job is claimed until it
	// returns, so a job longer than the lease timeout is never mistaken for
	// one whose worker died.
	var keeper *leaseKeeper
	if leaser != nil {
		keeper = newLeaseKeeper(leaser, lease, w.manager.LeaseTimeout(), cancelRun, logger)
		keeper.start(ctx)
		// Stopped however execute ends: a keeper left running would renew
		// the lease forever, and the job would never be reaped.
		defer keeper.finish()
	}

	execCtx := runCtx
	if job.Timeout > 0 {
		var cancel context.CancelFunc
		execCtx, cancel = context.WithTimeout(runCtx, job.Timeout)
		defer cancel()
	}

	result := w.processJobLeased(execCtx, job, logger, lease, keeper)

	if keeper != nil {
		if lost := keeper.finish(); errors.Is(lost, ErrLeaseLost) {
			// Not recorded either way: the job was put back on the queue
			// and is someone else's now, and the fenced acknowledgement
			// would be refused anyway.
			logger.Warn("job outcome not recorded: this worker no longer holds the job",
				"attempt", job.Attempt, "outcome", result.state, "error", result.err)
			return
		}
	}

	// Recorded on a context the worker's shutdown does not cancel: a job
	// that finished while its worker was stopping is finished, and an
	// outcome that fails to record leaves the job running until its lease
	// expires and it runs again.
	w.record(context.WithoutCancel(ctx), job, lease, leaser, result, logger)
}

// record stores a run's outcome, fenced by its lease when the driver can.
func (w *worker) record(hookCtx context.Context, job *JobRow, lease Lease, leaser LeaseDriver, result execResult, logger *slog.Logger) {
	ctx, cancel := context.WithTimeout(hookCtx, ackTimeout)
	defer cancel()
	driver := w.manager.Driver()

	notRecorded := func(err error) bool {
		if errors.Is(err, ErrJobNotClaimed) {
			logger.Warn("job outcome not recorded: the job was claimed again after this worker's lease expired",
				"attempt", job.Attempt, "outcome", result.state)
			return true
		}
		return false
	}

	if result.released {
		at := time.Now().Add(result.backoff)
		var err error
		if leaser != nil {
			err = leaser.ReleaseLeased(ctx, lease, at)
		} else {
			err = driver.ScheduleRetry(ctx, job.ID, result.err, at)
		}
		if err != nil && !notRecorded(err) {
			logger.Error("failed to put back a job waiting for its lock", "error", err)
		} else if err == nil {
			logger.Debug("job waiting for another to release its lock", "retry_in", result.backoff, "reason", result.err)
		}
		return
	}

	switch result.state {
	case StateCompleted:
		var err error
		if leaser != nil {
			err = leaser.CompleteLeased(ctx, lease, result.output)
		} else {
			err = driver.Complete(ctx, job.ID, result.output)
		}
		if err != nil && !notRecorded(err) {
			logger.Error("failed to mark job completed", "error", err)
		} else if err == nil {
			releaseRequestedLock(ctx, driver, job, logger)
		}

	case StateRetryable:
		at := time.Now().Add(result.backoff)
		var err error
		if leaser != nil {
			err = leaser.ScheduleRetryLeased(ctx, lease, result.err, at)
		} else {
			err = driver.ScheduleRetry(ctx, job.ID, result.err, at)
		}
		if err != nil {
			if !notRecorded(err) {
				logger.Error("failed to schedule retry", "error", err)
			}
		} else {
			// Info, not Debug: a job that failed and will be tried again is
			// the ordinary running commentary of a queue, and a deployment
			// that cannot see its retries cannot tell a slow dependency from
			// a stuck one.
			logger.Info("job scheduled for retry",
				"backoff", result.backoff, "attempt", job.Attempt, "error", result.err)
		}

	case StateFailed:
		var err error
		if leaser != nil {
			err = leaser.FailLeased(ctx, lease, result.err)
		} else {
			err = driver.Fail(ctx, job.ID, result.err)
		}
		if err != nil {
			if notRecorded(err) {
				// The job is another run's now; its failure hook is that
				// run's to call.
				return
			}
			logger.Error("failed to mark job failed", "error", err)
		} else {
			// Error, not Info. This is work the system accepted and will now
			// never do, and the attached error is the only record of why.
			// Info put it below the level a worker prints on a container
			// platform — logger raises a command's console to warn — so
			// the dashboard showed jobs cycling while the deployment's log
			// stayed empty.
			logger.Error("job failed permanently", "error", result.err,
				"attempt", job.Attempt, "max_attempts", job.MaxAttempts)
			releaseRequestedLock(ctx, driver, job, logger)
		}

		w.callFailedHook(hookCtx, job, result.err)
	}
}

// releaseRequestedLock releases the lock a job was queued holding
// (ReleaseLockWhenDone), once it is finished for good.
func releaseRequestedLock(ctx context.Context, driver Driver, job *JobRow, logger *slog.Logger) {
	key := job.Metadata[MetaReleaseLock]
	if key == "" {
		return
	}
	if err := driver.ReleaseLock(ctx, key, NodeID(job.Metadata[MetaReleaseLockOwner])); err != nil {
		logger.Warn("failed to release the lock the job was queued with; it expires on its own", "lock", key, "error", err)
	}
}

func (w *worker) lockRetryDelay() time.Duration {
	if w.manager != nil && w.manager.config.LockRetryDelay > 0 {
		return w.manager.config.LockRetryDelay
	}
	return DefaultLockRetryDelay
}

// lockJob takes the job's ShouldLock lock for this run, reporting whether it
// got it. The lock's owner is the run's lease, so two runs never share it —
// not two workers in one process, and not a run and its own successor — and
// it is renewed with the lease, so a job longer than LockTimeout keeps it.
func (w *worker) lockJob(ctx context.Context, key string, ttl time.Duration, lease Lease, keeper *leaseKeeper, logger *slog.Logger) (func(), bool, error) {
	if ttl <= 0 {
		ttl = w.manager.LeaseTimeout()
	}
	key = "job:" + key
	owner := lease.Owner()
	driver := w.manager.Driver()

	lockCtx, cancel := context.WithTimeout(ctx, ackTimeout)
	held, err := driver.AcquireLock(lockCtx, key, owner, ttl)
	cancel()
	if err != nil || !held {
		return nil, false, err
	}
	if keeper != nil {
		keeper.hold(key, owner, ttl)
	}
	return func() {
		if keeper != nil {
			keeper.unhold(key)
		}
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ackTimeout)
		defer cancel()
		if err := driver.ReleaseLock(releaseCtx, key, owner); err != nil {
			logger.Warn("failed to release a job's lock; it expires on its own", "lock", key, "error", err)
		}
	}, true, nil
}

func (w *worker) processJob(ctx context.Context, job *JobRow, logger *slog.Logger) execResult {
	lease := LeaseOf(job)
	if lease.NodeID == "" && w.manager != nil {
		lease.NodeID = w.manager.config.NodeID
	}
	return w.processJobLeased(ctx, job, logger, lease, nil)
}

func (w *worker) processJobLeased(ctx context.Context, job *JobRow, logger *slog.Logger, lease Lease, keeper *leaseKeeper) execResult {
	jobObj, err := w.decodeJob(job.Kind, job.Payload)
	if err != nil {
		return execResult{state: StateFailed, err: fmt.Errorf("decode error: %w", err)}
	}

	// A job with a lock key runs only while it holds that key, so two jobs
	// with the same key never run at once. One that finds the key taken did
	// not run: it goes back on the queue to wait its turn, without its
	// attempt counting — a job allowed one attempt would otherwise fail for
	// having waited.
	if locker, ok := jobObj.(ShouldLock); ok {
		if key := locker.LockKey(); key != "" {
			unlock, held, err := w.lockJob(ctx, key, locker.LockTimeout(), lease, keeper, logger)
			if err != nil {
				return execResult{released: true, backoff: w.lockRetryDelay(), err: fmt.Errorf("acquire lock %q: %w", key, err)}
			}
			if !held {
				return execResult{released: true, backoff: w.lockRetryDelay(), err: fmt.Errorf("lock %q is held by another job", key)}
			}
			defer unlock()
		}
	}

	// Before the middleware chain is built, so a JobMiddleware and the job's
	// own Handle can both reach the row. Metadata is the only thing that
	// travels from the process that queued the job to this one.
	ctx = ContextWithRow(ctx, job)
	execErr := runJob(ctx, jobObj, job.Payload)

	if execErr != nil {
		nextState, backoff := ComputeNextState(job, execErr)
		if nextState == StateRetryable {
			if retry, ok := jobObj.(ShouldRetryWithBackoff); ok {
				backoff = computeBackoffWithConfig(retry.RetryBackoff(), job.Attempt+1)
			}
			if retry, ok := jobObj.(ShouldRetryUntil); ok && !time.Now().Add(backoff).Before(retry.RetryUntil()) {
				nextState = StateFailed
				backoff = 0
			}
			if hook, ok := jobObj.(BeforeRetryHook); ok && nextState == StateRetryable {
				if hookErr := hook.BeforeRetry(ctx, job.Attempt, execErr); hookErr != nil {
					execErr = fmt.Errorf("before retry hook: %w", hookErr)
					nextState = StateFailed
					backoff = 0
				}
			}
		}
		return execResult{
			state:   nextState,
			err:     execErr,
			backoff: backoff,
		}
	}

	return execResult{
		state: StateCompleted,
	}
}

// runJob runs a decoded job as a worker does: through the global middleware
// and the job's own, around its BeforeHandle, Handle and AfterHandle hooks,
// with a panic returned as an error.
func runJob(ctx context.Context, jobObj Job, payload []byte) (execErr error) {
	middlewares := collectMiddlewares(jobObj)

	runFunc := func(ctx context.Context) error {
		if h, ok := jobObj.(BeforeHandleHook); ok {
			if err := h.BeforeHandle(ctx); err != nil {
				return fmt.Errorf("before handle hook: %w", err)
			}
		}

		if err := jobObj.Handle(ctx); err != nil {
			return err
		}

		if h, ok := jobObj.(AfterHandleHook); ok {
			if err := h.AfterHandle(ctx); err != nil {
				return fmt.Errorf("after handle hook: %w", err)
			}
		}

		return nil
	}

	for i := len(middlewares) - 1; i >= 0; i-- {
		mw := middlewares[i]
		next := runFunc
		runFunc = func(ctx context.Context) error {
			return mw(ctx, jobObj, payload, next)
		}
	}

	defer func() {
		if r := recover(); r != nil {
			execErr = fmt.Errorf("panic: %v\n%s", r, string(debug.Stack()))
		}
	}()
	return runFunc(ctx)
}

// Execute runs row on the calling goroutine as a worker would — decoded
// through the job registry, with the manager's base context, the row on the
// context, the middleware and the hooks — and returns the job's error. The
// row's state is not recorded anywhere: Execute is for a caller that holds
// the row itself, such as queuetest's RunPushed.
func (m *Manager) Execute(ctx context.Context, row *JobRow) error {
	job, err := decodeJob(row.Kind, row.Payload)
	if err != nil {
		return fmt.Errorf("tasker: decode %s: %w", row.Kind, err)
	}
	return runJob(ContextWithRow(m.jobContext(ctx), row), job, row.Payload)
}

func (w *worker) decodeJob(kind string, payload []byte) (Job, error) {
	return decodeJob(kind, payload)
}

// decodeJob makes the job registered for kind and decodes payload into it.
func decodeJob(kind string, payload []byte) (Job, error) {
	factory, err := resolveKind(kind)
	if err != nil {
		return nil, err
	}

	job := factory()
	if err := json.Unmarshal(payload, job); err != nil {
		return nil, err
	}

	return job, nil
}

func collectMiddlewares(job Job) []JobMiddleware {
	var middlewares []JobMiddleware
	middlewares = append(middlewares, GetGlobalMiddlewares()...)
	if mw, ok := job.(ShouldMiddleware); ok {
		middlewares = append(middlewares, mw.Middleware()...)
	}
	return middlewares
}

func (w *worker) callFailedHook(ctx context.Context, job *JobRow, err error) {
	jobObj, decodeErr := w.decodeJob(job.Kind, job.Payload)
	if decodeErr != nil {
		slog.Error("failed to decode job for failed hook", "error", decodeErr)
		return
	}

	if f, ok := jobObj.(ShouldFail); ok {
		if hookErr := f.Failed(ctx, job.Payload, err); hookErr != nil {
			slog.Error("failed hook returned error", "error", hookErr)
		}
	}
}

type PoolManager struct {
	mu      sync.RWMutex
	pools   map[QueueName]*Pool
	manager *Manager
}

func NewPoolManager(mgr *Manager) *PoolManager {
	return &PoolManager{
		pools:   make(map[QueueName]*Pool),
		manager: mgr,
	}
}

func (pm *PoolManager) StartPool(ctx context.Context, queue QueueName, concurrency int) (*Pool, error) {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	if _, exists := pm.pools[queue]; exists {
		return nil, fmt.Errorf("pool already exists for queue %s", queue)
	}

	pool := NewPool(pm.manager, queue, concurrency)
	if err := pool.Start(ctx); err != nil {
		return nil, err
	}
	pm.pools[queue] = pool
	return pool, nil
}

func (pm *PoolManager) StopPool(ctx context.Context, queue QueueName) error {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	pool, exists := pm.pools[queue]
	if !exists {
		return nil
	}

	if err := pool.Stop(ctx); err != nil {
		return err
	}
	delete(pm.pools, queue)
	return nil
}

func (pm *PoolManager) ScalePool(queue QueueName, target int) error {
	pm.mu.RLock()
	defer pm.mu.RUnlock()

	pool, exists := pm.pools[queue]
	if !exists {
		return fmt.Errorf("no pool for queue %s", queue)
	}

	return pool.Scale(target)
}

func (pm *PoolManager) StopAll(ctx context.Context) error {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	for queue, pool := range pm.pools {
		if err := pool.Stop(ctx); err != nil {
			return err
		}
		delete(pm.pools, queue)
	}
	return nil
}

func (pm *PoolManager) WorkerCount() int {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	total := 0
	for _, pool := range pm.pools {
		total += pool.WorkerCount()
	}
	return total
}

func (pm *PoolManager) Pools() map[QueueName]*Pool {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	pools := make(map[QueueName]*Pool)
	for k, v := range pm.pools {
		pools[k] = v
	}
	return pools
}
