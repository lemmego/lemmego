package queue

import (
	"context"
	"errors"

	"lemmego.org/app"
	"lemmego.org/tasker"
)

var ErrNotInitialized = errors.New("queue: provider is not initialized")

// manager is the queue to dispatch onto: the manager of the application ctx
// belongs to when it carries one — a request's, a job's, a command's — and
// the process-wide one only for a context that carries no application.
// Preferring the context's is what keeps two applications in one process,
// such as two tests running in parallel, from dispatching onto each other's
// queue; an application with no queue gets ErrNotInitialized, not another's.
func manager(ctx context.Context) (*tasker.Manager, error) {
	if ctx != nil {
		if a, ok := app.FromContext(ctx); ok {
			if mgr, ok := app.Lookup[*tasker.Manager](a); ok && mgr != nil {
				return mgr, nil
			}
			return nil, ErrNotInitialized
		}
	}
	mgr := tasker.Global()
	if mgr == nil {
		return nil, ErrNotInitialized
	}
	return mgr, nil
}

func Dispatch(ctx context.Context, job tasker.Job, opts ...tasker.DispatchOpt) (*tasker.JobRow, error) {
	mgr, err := manager(ctx)
	if err != nil {
		return nil, err
	}
	return mgr.Dispatch(ctx, job, opts...)
}

func DispatchBatch(ctx context.Context, jobs []tasker.Job, opts ...tasker.DispatchOpt) ([]*tasker.JobRow, error) {
	mgr, err := manager(ctx)
	if err != nil {
		return nil, err
	}
	return mgr.DispatchBatch(ctx, jobs, opts...)
}

func Chain(ctx context.Context, jobs []tasker.Job, opts ...tasker.DispatchOpt) ([]*tasker.JobRow, error) {
	mgr, err := manager(ctx)
	if err != nil {
		return nil, err
	}
	return mgr.Chain(ctx, jobs, opts...)
}

func Retry(ctx context.Context, id tasker.JobID) (*tasker.JobRow, error) {
	mgr, err := manager(ctx)
	if err != nil {
		return nil, err
	}
	return mgr.Retry(ctx, id)
}

func Cancel(ctx context.Context, id tasker.JobID) (*tasker.JobRow, error) {
	mgr, err := manager(ctx)
	if err != nil {
		return nil, err
	}
	return mgr.Cancel(ctx, id)
}

func GetJob(ctx context.Context, id tasker.JobID) (*tasker.JobRow, error) {
	mgr, err := manager(ctx)
	if err != nil {
		return nil, err
	}
	return mgr.GetJob(ctx, id)
}

func RegisterJob(name string, factory tasker.JobFactory) {
	tasker.RegisterJob(name, factory)
}

func AddGlobalMiddleware(mw tasker.JobMiddleware) {
	tasker.AddGlobalMiddleware(mw)
}
