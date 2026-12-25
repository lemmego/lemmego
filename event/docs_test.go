package event_test

import (
	"context"
	"errors"
	"testing"

	"lemmego.org/app"
	"lemmego.org/event"
	"lemmego.org/orm"
	"lemmego.org/tasker"
)

// The shapes the Event System page and the events skill show, compiled and
// run, so the page cannot describe an API that does not exist.
type docsUserRegistered struct{ Name, Email string }

type docsOrderPlaced struct{ OrderID uint64 }

type docsSendWelcomeEmail struct {
	Email string `json:"email"`
}

func (*docsSendWelcomeEmail) Handle(context.Context) error { return nil }

func TestTheDocumentedShapes(t *testing.T) {
	var heard []string
	register := func(l *event.Listeners) {
		event.Listen(l, func(ctx context.Context, e docsUserRegistered) error {
			heard = append(heard, "audit "+e.Email)
			return nil
		})
		event.Listen(l, func(ctx context.Context, e docsUserRegistered) error { return nil }).StopOnError()
		event.ListenQueued(l, func(e docsUserRegistered) *docsSendWelcomeEmail {
			return &docsSendWelcomeEmail{Email: e.Email}
		})
		event.Listen(l, func(ctx context.Context, _ app.ServerStoppingEvent) error { return nil })
		event.Listen(l, func(ctx context.Context, _ app.ServerStartedEvent) error { return nil })
	}
	a := app.Configure(app.WithListeners(register))
	var queued int
	a.Events().UseQueue(func(context.Context, tasker.Job) error { queued++; return nil })
	ctx := app.ContextWithApp(context.Background(), a)

	if err := event.Dispatch(ctx, docsUserRegistered{Name: "Ada", Email: "ada@example.com"}); err != nil {
		t.Fatal(err)
	}
	if len(heard) != 1 || queued != 1 {
		t.Fatalf("heard %v, queued %d", heard, queued)
	}
	if err := event.Dispatch(event.Muted(ctx), docsUserRegistered{}); err != nil || len(heard) != 1 {
		t.Fatalf("muted: %v %v", err, heard)
	}
	if err := event.Dispatch(context.Background(), docsUserRegistered{}); !errors.Is(err, event.ErrNoListeners) {
		t.Fatalf("background: %v", err)
	}
	// *orm.Tx is an AfterCommitter, which DispatchAfterCommit takes.
	var _ event.AfterCommitter = (*orm.Tx)(nil)
	if tx, ok := orm.TxFrom(ctx); ok {
		_ = event.DispatchAfterCommit(tx, ctx, docsOrderPlaced{OrderID: 1})
	}
}
