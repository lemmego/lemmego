package coordinator

import (
	"context"
	"errors"
	"testing"
	"time"

	"lemmego.org/tasker"
)

type coordinatorDriver struct {
	tasker.Driver
	registerErr   error
	deregisterErr error
	leader        bool
	leaderErr     error
	elected       bool
	electionErr   error
	electionCalls int
	nodes         []tasker.NodeInfo
	lock          bool
	lockErr       error
	lastNode      tasker.NodeID
	lastKey       string
}

func (d *coordinatorDriver) RegisterNode(_ context.Context, node tasker.NodeInfo, _ time.Duration) error {
	d.lastNode = node.ID
	return d.registerErr
}

func (d *coordinatorDriver) DeregisterNode(_ context.Context, nodeID tasker.NodeID) error {
	d.lastNode = nodeID
	return d.deregisterErr
}

func (d *coordinatorDriver) IsLeader(context.Context, tasker.NodeID) (bool, error) {
	return d.leader, d.leaderErr
}

func (d *coordinatorDriver) LeaderElection(context.Context, tasker.NodeID, time.Duration) (bool, error) {
	d.electionCalls++
	return d.elected, d.electionErr
}

func (d *coordinatorDriver) ListNodes(context.Context) ([]tasker.NodeInfo, error) {
	return d.nodes, nil
}

func (d *coordinatorDriver) AcquireLock(_ context.Context, key string, nodeID tasker.NodeID, _ time.Duration) (bool, error) {
	d.lastKey, d.lastNode = key, nodeID
	return d.lock, d.lockErr
}

func (d *coordinatorDriver) ReleaseLock(_ context.Context, key string, nodeID tasker.NodeID) error {
	d.lastKey, d.lastNode = key, nodeID
	return d.lockErr
}

func TestDefaultConfigAndLifecycle(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.HeartbeatTTL != 10*time.Second || cfg.LeaderTTL != 15*time.Second {
		t.Fatalf("default config = %#v", cfg)
	}
	driver := &coordinatorDriver{}
	c := New(tasker.NewManager(tasker.WithDriver(driver)), Config{
		NodeID: "node-a", Host: "localhost", Port: 8080,
		Queues: []tasker.QueueName{"default"}, WorkerCount: 2,
		HeartbeatTTL: time.Hour, LeaderTTL: time.Hour,
	})
	if err := c.Stop(context.Background()); err != nil {
		t.Fatalf("stopping before start: %v", err)
	}
	if err := c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !c.running || driver.lastNode != "node-a" {
		t.Fatalf("coordinator did not register: running=%v node=%q", c.running, driver.lastNode)
	}
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("second start: %v", err)
	}
	if err := c.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.running || driver.lastNode != "node-a" {
		t.Fatalf("coordinator did not stop cleanly: running=%v node=%q", c.running, driver.lastNode)
	}
	if err := c.Stop(context.Background()); err != nil {
		t.Fatalf("second stop: %v", err)
	}
}

func TestCoordinatorDelegatesNodeAndLockOperations(t *testing.T) {
	driver := &coordinatorDriver{
		nodes: []tasker.NodeInfo{{ID: "node-a"}},
		lock:  true,
	}
	c := New(tasker.NewManager(tasker.WithDriver(driver)), Config{NodeID: "node-a"})
	ctx := context.Background()
	if leader, err := c.IsLeader(ctx); err != nil || leader {
		t.Fatalf("leader = %v, err = %v", leader, err)
	}
	nodes, err := c.ListNodes(ctx)
	if err != nil || len(nodes) != 1 || nodes[0].ID != "node-a" {
		t.Fatalf("nodes = %#v, err = %v", nodes, err)
	}
	if acquired, err := c.AcquireLock(ctx, "import", time.Minute); err != nil || !acquired || driver.lastKey != "import" || driver.lastNode != "node-a" {
		t.Fatalf("lock = %v, err = %v, key=%q node=%q", acquired, err, driver.lastKey, driver.lastNode)
	}
	if err := c.ReleaseLock(ctx, "import"); err != nil || driver.lastKey != "import" || driver.lastNode != "node-a" {
		t.Fatalf("release error = %v, key=%q node=%q", err, driver.lastKey, driver.lastNode)
	}
}

func TestTryBecomeLeaderOnlyElectsWhenNotAlreadyLeader(t *testing.T) {
	driver := &coordinatorDriver{leader: true, elected: true}
	c := New(tasker.NewManager(tasker.WithDriver(driver)), Config{NodeID: "node-a", LeaderTTL: time.Minute})
	c.tryBecomeLeader(context.Background())
	if driver.electionCalls != 0 {
		t.Fatalf("already-leading node ran election %d times", driver.electionCalls)
	}

	driver.leader = false
	driver.electionErr = errors.New("election unavailable")
	c.tryBecomeLeader(context.Background()) // an election failure is handled locally
	if driver.electionCalls != 1 {
		t.Fatalf("election calls = %d", driver.electionCalls)
	}
	driver.electionErr = nil
	c.tryBecomeLeader(context.Background())
	if driver.electionCalls != 2 {
		t.Fatalf("election calls = %d", driver.electionCalls)
	}
}
