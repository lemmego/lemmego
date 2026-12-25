package tasker

import (
	"context"
	"fmt"
	"testing"
)

// benchDriver accepts every enqueue and keeps nothing, so a benchmark
// measures what Dispatch does before the driver: the row, the kind, the
// payload.
type benchDriver struct{ Driver }

func (benchDriver) Enqueue(context.Context, *JobRow) error { return nil }

type benchDispatchJob struct {
	UserID uint64 `json:"user_id"`
}

func (*benchDispatchJob) Handle(context.Context) error { return nil }

func init() {
	RegisterJob(fmt.Sprintf("%T", (*benchDispatchJob)(nil)), func() Job { return &benchDispatchJob{} })
}

// BenchmarkDispatch dispatches a job registered the v0.7 way, by its %T
// name.
func BenchmarkDispatch(b *testing.B) {
	m := NewManager(WithDriver(benchDriver{}))
	ctx := context.Background()
	job := &benchDispatchJob{UserID: 42}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := m.Dispatch(ctx, job); err != nil {
			b.Fatal(err)
		}
	}
}

type benchRegisteredJob struct {
	UserID uint64 `json:"user_id"`
}

func (*benchRegisteredJob) Handle(context.Context) error { return nil }

func init() { Register[*benchRegisteredJob]() }

// BenchmarkDispatchRegistered dispatches a job registered by type, as
// jobs_gen.go registers one.
func BenchmarkDispatchRegistered(b *testing.B) {
	m := NewManager(WithDriver(benchDriver{}))
	ctx := context.Background()
	job := &benchRegisteredJob{UserID: 42}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := m.Dispatch(ctx, job); err != nil {
			b.Fatal(err)
		}
	}
}
