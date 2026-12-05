package cmd

import (
	"context"
	"testing"
	"time"

	"lemmego.org/tasker"
)

type commandDriver struct {
	tasker.Driver
	retried, cancelled int
	pruned             []tasker.State
	pruneCalls         int
	queueStats         int
}

func (d *commandDriver) Retry(context.Context, tasker.JobID) (*tasker.JobRow, error) {
	d.retried++
	return nil, nil
}
func (d *commandDriver) Cancel(context.Context, tasker.JobID) (*tasker.JobRow, error) {
	d.cancelled++
	return nil, nil
}
func (d *commandDriver) Prune(_ context.Context, _ time.Time, states []tasker.State) (int64, error) {
	d.pruneCalls++
	d.pruned = states
	return int64(len(states)), nil
}
func (d *commandDriver) QueueStats(_ context.Context, queue tasker.QueueName) (*tasker.QueueStats, error) {
	d.queueStats++
	return &tasker.QueueStats{Queue: queue}, nil
}

func TestJobManagementCommandsRegisterAndHandleUnavailableManager(t *testing.T) {
	root := JobCommand(nil)
	if root.Use != "tasker:job" {
		t.Fatalf("job command use = %q", root.Use)
	}
	for _, name := range []string{"retry", "cancel", "clear"} {
		cmd, _, err := root.Find([]string{name, "1"})
		if err != nil {
			t.Fatalf("find %s command: %v", name, err)
		}
		if cmd == nil || cmd.RunE == nil {
			t.Fatalf("%s command missing RunE", name)
		}
		args := []string{"1"}
		if name == "clear" {
			args = nil
		}
		if err := cmd.RunE(cmd, args); err != nil {
			t.Errorf("%s with no global manager: %v", name, err)
		}
	}
	cmd, _, _ := root.Find([]string{"retry"})
	if err := cmd.Args(cmd, nil); err == nil {
		t.Error("retry accepted a missing job id")
	}

	driver := &commandDriver{}
	tasker.SetGlobal(tasker.NewManager(tasker.WithDriver(driver)))
	t.Cleanup(func() { tasker.SetGlobal(nil) })
	for _, name := range []string{"retry", "cancel"} {
		cmd, _, _ := root.Find([]string{name, "not-a-number"})
		if err := cmd.RunE(cmd, []string{"not-a-number"}); err == nil {
			t.Errorf("%s accepted a non-numeric id", name)
		}
		cmd, _, _ = root.Find([]string{name, "9"})
		if err := cmd.RunE(cmd, []string{"9"}); err != nil {
			t.Errorf("%s valid id: %v", name, err)
		}
	}
	clear, _, _ := root.Find([]string{"clear"})
	if err := clear.RunE(clear, nil); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if driver.retried != 1 || driver.cancelled != 1 || driver.pruneCalls != 1 {
		t.Fatalf("commands did not reach the driver: %#v", driver)
	}
}

func TestQueueCommandRegistersListAndHandlesUnavailableManager(t *testing.T) {
	root := QueueCommand(nil)
	if root.Use != "tasker:queue" {
		t.Fatalf("queue command use = %q", root.Use)
	}
	cmd, _, err := root.Find([]string{"list"})
	if err != nil || cmd == nil || cmd.RunE == nil {
		t.Fatalf("list command = %v, %v", cmd, err)
	}
	cmd.SetContext(context.Background())
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("list with no global manager: %v", err)
	}
	driver := &commandDriver{}
	tasker.SetGlobal(tasker.NewManager(tasker.WithDriver(driver)))
	t.Cleanup(func() { tasker.SetGlobal(nil) })
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("list with manager: %v", err)
	}
	if driver.queueStats != 1 {
		t.Fatalf("QueueStats called %d times, want once", driver.queueStats)
	}
}

func TestWorkerCommandExposesQueueAndConcurrencyFlags(t *testing.T) {
	cmd := WorkCommand(nil)
	if cmd.Use != "tasker:work" {
		t.Fatalf("work command use = %q", cmd.Use)
	}
	queue, err := cmd.Flags().GetStringSlice("queue")
	if err != nil || len(queue) != 1 || queue[0] != "default" {
		t.Fatalf("queue flag = %v, %v", queue, err)
	}
	workers, err := cmd.Flags().GetInt("workers")
	if err != nil || workers != 3 {
		t.Fatalf("workers flag = %d, %v", workers, err)
	}
}
