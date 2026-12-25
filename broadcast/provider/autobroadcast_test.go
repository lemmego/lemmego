package provider_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	_ "github.com/glebarez/go-sqlite"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/broadcast"
	"lemmego.org/broadcast/broadcasttest"
	bprovider "lemmego.org/broadcast/provider"
	ormconnector "lemmego.org/connectors/orm"
	"lemmego.org/event"
	"lemmego.org/orm"
)

// postUpdated opts in to broadcasting; postViewed does not.
type postUpdated struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

func (e postUpdated) BroadcastOn() []broadcast.Channel {
	return []broadcast.Channel{broadcast.Private("post", e.ID), "posts"}
}

type postViewed struct{ ID string }

// renamed names itself and sends a payload of its own.
type renamed struct{ ID string }

func (e renamed) BroadcastOn() []broadcast.Channel { return []broadcast.Channel{"posts"} }
func (e renamed) BroadcastAs() string              { return "post.renamed" }
func (e renamed) BroadcastWith() any               { return map[string]string{"post": e.ID} }

var errRollback = errors.New("roll back")

// published counts what the fake has recorded, for a listener to note.
var published func() int

func autoApp(t *testing.T, withDB bool, routes func(r app.Router), order *[]string) *apptest.App {
	t.Helper()
	opts := []apptest.Option{
		apptest.WithListeners(func(l *event.Listeners) {
			event.Listen(l, func(context.Context, postUpdated) error {
				*order = append(*order, fmt.Sprintf("listener after %d publishes", published()))
				return nil
			})
		}),
		apptest.WithRoutes(func(a app.App) { routes(a.Router()) }),
	}
	providers := []app.Provider{&bprovider.Provider{Configure: origins("https://example.com")}}
	if withDB {
		opts = append(opts,
			apptest.WithEnv(map[string]string{"DB_CONNECTION": "sqlite", "DB_DRIVER": "sqlite", "DB_URL": "", "DB_DATABASE": "./storage/unused.sqlite"}),
			apptest.WithScratchSQLite())
		providers = append([]app.Provider{&ormconnector.Provider{}}, providers...)
	}
	return apptest.New(t, append(opts, apptest.WithProviders(providers...))...)
}

// Dispatching an event that implements Broadcastable runs its listeners and
// then publishes it to each channel it names, under its type's name with
// its JSON as the payload; an event that does not opt in is not published.
func TestADispatchedBroadcastableEventIsPublishedToItsChannels(t *testing.T) {
	var order []string
	a := autoApp(t, false, func(r app.Router) {
		r.Post("/posts", func(c app.Context) error {
			if err := event.Dispatch(c, postViewed{ID: "7"}); err != nil {
				return err
			}
			if err := event.Dispatch(c, postUpdated{ID: "7", Title: "Renamed"}); err != nil {
				return err
			}
			return event.Dispatch(c, renamed{ID: "7"})
		})
	}, &order)
	sent := broadcasttest.Fake(a)
	published = func() int { return len(sent.Broadcasts()) }

	a.Post("/posts").Send().AssertStatus(200)

	sent.AssertBroadcast[postUpdated](broadcast.Private("post", "7"), func(e postUpdated) bool { return e.Title == "Renamed" })
	sent.AssertBroadcast[postUpdated]("posts")
	sent.AssertNotBroadcast[postViewed]("")
	all := sent.Broadcasts()
	if len(all) != 3 {
		t.Fatalf("%d publishes, want 3 (two channels and the renamed event)", len(all))
	}
	if all[0].Event.Name != "postUpdated" || string(all[0].Event.Data) != `{"id":"7","title":"Renamed"}` {
		t.Fatalf("published as %q %s", all[0].Event.Name, all[0].Event.Data)
	}
	if all[0].Event.ID == all[1].Event.ID {
		t.Fatal("the two channels' copies share an id, so a client on both would drop the second")
	}
	if all[2].Event.Name != "post.renamed" || string(all[2].Event.Data) != `{"post":"7"}` {
		t.Fatalf("BroadcastAs/BroadcastWith ignored: %q %s", all[2].Event.Name, all[2].Event.Data)
	}
	if strings.Join(order, ",") != "listener after 0 publishes" {
		t.Fatalf("ran %v; want the listener before the publishes", order)
	}
}

// Inside an ambient transaction the publish waits for the commit, and a
// rollback publishes nothing; the listeners still run when dispatched.
func TestAnAutoBroadcastWaitsForTheCommitAndARollbackSendsNothing(t *testing.T) {
	var order []string
	seenInside := -1
	var sent *broadcasttest.FakeBroadcasts
	a := autoApp(t, true, func(r app.Router) {
		r.Post("/commit", func(c app.Context) error {
			return orm.Transaction(c, func(ctx context.Context) error {
				if err := event.Dispatch(ctx, postUpdated{ID: "1", Title: "kept"}); err != nil {
					return err
				}
				seenInside = len(sent.Broadcasts())
				return nil
			})
		})
		r.Post("/rollback", func(c app.Context) error {
			err := orm.Transaction(c, func(ctx context.Context) error {
				if err := event.Dispatch(ctx, postUpdated{ID: "2", Title: "lost"}); err != nil {
					return err
				}
				return errRollback
			})
			if !errors.Is(err, errRollback) {
				return err
			}
			return c.JSON(app.M{"rolled_back": true})
		})
	}, &order)
	sent = broadcasttest.Fake(a)
	published = func() int { return len(sent.Broadcasts()) }

	a.Post("/commit").Send().AssertStatus(200)
	if seenInside != 0 {
		t.Fatalf("%d publishes before the commit; want none until it commits", seenInside)
	}
	sent.AssertBroadcastTimes[postUpdated]("", 2, func(e postUpdated) bool { return e.Title == "kept" })

	sent.Reset()
	order = nil
	a.Post("/rollback").Send().AssertStatus(200)
	if strings.Join(order, ",") != "listener after 0 publishes" {
		t.Fatalf("ran %v inside the rolled-back transaction; want the listener", order)
	}
	sent.AssertNothingBroadcast()
}
