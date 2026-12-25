// Package jobs is the jobs generator's fixture: two jobs and several types
// that are not.
package jobs

import (
	"context"
	stdctx "context"
)

// SendDigest is a job by pointer.
type SendDigest struct {
	UserID int `json:"user_id"`
}

func (j *SendDigest) Handle(ctx context.Context) error { return nil }

// PruneDrafts is a job by value, through a renamed import.
type PruneDrafts struct{}

func (PruneDrafts) Handle(stdctx.Context) error { return nil }

type notAJob struct{}

type wrongParams struct{}

func (wrongParams) Handle(ctx context.Context, n int) error { return nil }

type wrongResult struct{}

func (wrongResult) Handle(ctx context.Context) bool { return true }

type Generic[T any] struct{}

func (*Generic[T]) Handle(context.Context) error { return nil }

type Handler interface{ Handle(context.Context) error }

type Alias = SendDigest
