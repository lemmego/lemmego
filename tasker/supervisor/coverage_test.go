package supervisor

import (
	"context"
	"errors"
	"testing"
	"time"

	"lemmego.org/tasker"
)

func TestDefaultConfigSetsAUsableDefaultQueue(t *testing.T) {
	cfg := DefaultConfig()
	queue, ok := cfg.Queues["default"]
	if !ok || queue.MinWorkers != 1 || queue.MaxWorkers != 10 {
		t.Fatalf("default queue config = %#v", cfg.Queues)
	}
	if cfg.HeartbeatInterval <= 0 || cfg.RequeueInterval <= 0 || cfg.RequeueTimeout <= 0 || cfg.PruneInterval <= 0 || cfg.PruneAfter <= 0 || cfg.EnableAutoscale {
		t.Fatalf("default intervals or autoscale setting = %#v", cfg)
	}
}

type recordingPoolManager struct {
	started, stopped []tasker.QueueName
	scaled           map[tasker.QueueName]int
	workers          int
	pools            map[tasker.QueueName]*tasker.Pool
}

func (m *recordingPoolManager) StartPool(_ context.Context, queue tasker.QueueName, _ int) (*tasker.Pool, error) {
	m.started = append(m.started, queue)
	return nil, nil
}

func (m *recordingPoolManager) StopPool(_ context.Context, queue tasker.QueueName) error {
	m.stopped = append(m.stopped, queue)
	return nil
}

func (m *recordingPoolManager) ScalePool(queue tasker.QueueName, target int) error {
	if m.scaled == nil {
		m.scaled = make(map[tasker.QueueName]int)
	}
	m.scaled[queue] = target
	return nil
}

func (*recordingPoolManager) StopAll(context.Context) error { return nil }

func (m *recordingPoolManager) WorkerCount() int { return m.workers }

func (m *recordingPoolManager) Pools() map[tasker.QueueName]*tasker.Pool {
	return m.pools
}

func TestSupervisorQueueControlsDelegateToPoolManager(t *testing.T) {
	manager := &recordingPoolManager{workers: 4}
	s := &Supervisor{
		config: Config{Queues: map[tasker.QueueName]QueueConfig{
			"default": {MaxWorkers: 6, MinWorkers: 1},
		}},
		poolMgr: manager,
	}
	if err := s.PauseQueue("default"); err != nil || manager.scaled["default"] != 0 {
		t.Fatalf("PauseQueue error=%v scaled=%v", err, manager.scaled)
	}
	if err := s.ResumeQueue("default"); err != nil || manager.scaled["default"] != 6 {
		t.Fatalf("ResumeQueue error=%v scaled=%v", err, manager.scaled)
	}
	if err := s.ScaleQueue("default", 3); err != nil || manager.scaled["default"] != 3 {
		t.Fatalf("ScaleQueue error=%v scaled=%v", err, manager.scaled)
	}
	if got := s.WorkerCount(); got != 4 {
		t.Fatalf("WorkerCount = %d, want 4", got)
	}
	if s.Pools() != nil {
		t.Fatalf("Pools = %#v, want nil", s.Pools())
	}
}

func TestComputeDesiredWorkersClampsQueueDepthToConfiguredBounds(t *testing.T) {
	s := &Supervisor{}
	cfg := QueueConfig{MinWorkers: 2, MaxWorkers: 8}
	cases := []struct {
		name  string
		stats *tasker.QueueStats
		want  int
	}{
		{"idle queue", &tasker.QueueStats{}, 2},
		{"below minimum", &tasker.QueueStats{Available: 2}, 2},
		{"uses retryable jobs", &tasker.QueueStats{Retryable: 6}, 3},
		{"combines available and retryable", &tasker.QueueStats{Available: 4, Retryable: 4}, 4},
		{"caps at maximum", &tasker.QueueStats{Available: 40}, 8},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := s.computeDesiredWorkers(tc.stats, cfg); got != tc.want {
				t.Fatalf("desired workers = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestSupervisorExposesPoolAndQueueSnapshots(t *testing.T) {
	s := New(tasker.NewManager(), Config{
		Queues: map[tasker.QueueName]QueueConfig{
			"default": {MaxWorkers: 3, MinWorkers: 1},
			"emails":  {MaxWorkers: 2, MinWorkers: 1},
		},
		HeartbeatInterval: 5 * time.Second,
	})
	if got := len(s.Queues()); got != 2 {
		t.Fatalf("queues = %#v", s.Queues())
	}
	if s.WorkerCount() != 0 || len(s.Pools()) != 0 {
		t.Fatalf("unstarted pool state: workers=%d pools=%#v", s.WorkerCount(), s.Pools())
	}
	if err := s.PauseQueue("not-configured"); err != nil {
		t.Fatalf("pausing an unknown queue: %v", err)
	}
	if err := s.ResumeQueue("not-configured"); err != nil {
		t.Fatalf("resuming an unknown queue: %v", err)
	}
}

type supervisorDriver struct {
	tasker.Driver
	registered, deregistered bool
	heartbeats               int
	requeued                 time.Duration
	pruned                   time.Time
	pruneStates              []tasker.State
	queueStats               map[tasker.QueueName]*tasker.QueueStats
	queueStatsErr            error
	requeueCount             int64
	requeueErr               error
	pruneCount               int64
	pruneErr                 error
}

func (d *supervisorDriver) RegisterNode(context.Context, tasker.NodeInfo, time.Duration) error {
	d.registered = true
	return nil
}
func (d *supervisorDriver) DeregisterNode(context.Context, tasker.NodeID) error {
	d.deregistered = true
	return nil
}
func (d *supervisorDriver) Heartbeat(context.Context, tasker.NodeID, time.Duration) error {
	d.heartbeats++
	return nil
}
func (d *supervisorDriver) QueueStats(_ context.Context, queue tasker.QueueName) (*tasker.QueueStats, error) {
	if d.queueStatsErr != nil {
		return nil, d.queueStatsErr
	}
	return d.queueStats[queue], nil
}
func (d *supervisorDriver) RequeueStale(_ context.Context, timeout time.Duration) (int64, error) {
	d.requeued = timeout
	return d.requeueCount, d.requeueErr
}
func (d *supervisorDriver) Prune(_ context.Context, before time.Time, states []tasker.State) (int64, error) {
	d.pruned = before
	d.pruneStates = states
	return d.pruneCount, d.pruneErr
}

func TestSupervisorLifecycleAndPeriodicMaintenance(t *testing.T) {
	driver := &supervisorDriver{}
	manager := tasker.NewManager(tasker.WithDriver(driver), tasker.WithNodeID("supervisor-test"))
	poolManager := &recordingPoolManager{workers: 2}
	cfg := Config{
		Queues: map[tasker.QueueName]QueueConfig{
			"default": {MaxWorkers: 4, MinWorkers: 1},
		},
		HeartbeatInterval: time.Second,
		RequeueInterval:   time.Hour,
		RequeueTimeout:    2 * time.Minute,
		PruneInterval:     time.Hour,
		PruneAfter:        24 * time.Hour,
		EnableAutoscale:   true,
	}
	s := New(manager, cfg)
	s.poolMgr = poolManager
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !driver.registered || len(poolManager.started) != 1 || poolManager.started[0] != "default" {
		t.Fatalf("start did not register the node and queue: driver=%#v pool=%#v", driver, poolManager)
	}
	if err := s.Start(ctx); err != nil {
		t.Fatalf("second Start: %v", err)
	}
	if len(poolManager.started) != 1 {
		t.Fatalf("second Start made another pool: %v", poolManager.started)
	}

	driver.queueStats = map[tasker.QueueName]*tasker.QueueStats{
		"default": {Available: 8},
	}
	s.doHeartbeat(ctx)
	s.doRequeue(ctx)
	s.doPrune(ctx)
	s.doAutoscale(ctx)
	if driver.heartbeats != 1 || driver.requeued != cfg.RequeueTimeout || !driver.pruned.Before(time.Now()) {
		t.Fatalf("periodic maintenance did not reach driver: %#v", driver)
	}
	if len(driver.pruneStates) != 3 || poolManager.scaled["default"] != 4 {
		t.Fatalf("maintenance state or autoscale result wrong: driver=%#v scaled=%v", driver, poolManager.scaled)
	}

	waited := make(chan struct{})
	go func() { s.Wait(); close(waited) }()
	if err := s.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case <-waited:
	case <-time.After(time.Second):
		t.Fatal("Wait did not return after Stop")
	}
	if !driver.deregistered {
		t.Fatal("Stop did not deregister the node")
	}
	if err := s.Stop(ctx); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
}

func TestSupervisorMaintenanceContinuesAcrossDriverFailures(t *testing.T) {
	driver := &supervisorDriver{
		queueStatsErr: errors.New("stats unavailable"),
		requeueErr:    errors.New("requeue unavailable"),
		pruneErr:      errors.New("prune unavailable"),
	}
	s := New(tasker.NewManager(tasker.WithDriver(driver)), Config{
		Queues:          map[tasker.QueueName]QueueConfig{"default": {MaxWorkers: 3, MinWorkers: 1}},
		RequeueTimeout:  time.Minute,
		PruneAfter:      time.Hour,
		EnableAutoscale: true,
	})
	s.doRequeue(context.Background())
	s.doPrune(context.Background())
	s.doAutoscale(context.Background())
	if driver.requeued != time.Minute || driver.pruned.IsZero() {
		t.Fatalf("failed maintenance was not attempted: %#v", driver)
	}
}
