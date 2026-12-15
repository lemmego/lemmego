package audit

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"lemmego.org/app"
)

// PruneJob removes entries older than Retention: a retention policy as one
// scheduled job. Register it with the queue and run it daily from the
// scheduler; it carries no state worth queueing, so a factory rebuilds it.
type PruneJob struct {
	App       app.App                      `json:"-"`
	StoreFor  func(app.App) (Store, error) `json:"-"`
	Retention time.Duration                `json:"retention"`
}

func (j *PruneJob) Handle(ctx context.Context) error {
	if j.StoreFor == nil || j.Retention <= 0 {
		return errors.New("audit: PruneJob needs a store and a retention")
	}
	store, err := j.StoreFor(j.App)
	if err != nil {
		return err
	}
	removed, err := store.Prune(ctx, time.Now().Add(-j.Retention))
	if err == nil && removed > 0 {
		slog.Info("audit: pruned old entries", "removed", removed, "retention", j.Retention)
	}
	return err
}
