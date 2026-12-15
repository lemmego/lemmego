package audit_test

import (
	"net/http"
	"regexp"
	"testing"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/audit"
	"lemmego.org/config"
)

// A successful change is recorded after its handler: named after its route,
// about the record its last param names, with the fields it was sent and
// none of its secrets. A failed change, a refused one, a read and a skipped
// route leave nothing.
func TestMiddlewareRecordsSuccessfulChanges(t *testing.T) {
	store := audit.NewMemoryStore()
	trail := audit.Middleware(audit.MiddlewareOptions{
		StoreFor: func(app.App) (audit.Store, error) { return store, nil },
		Scope:    func(app.Context) (string, bool) { return "acme", true },
		Actor:    func(app.Context) audit.Actor { return audit.Actor{Kind: "user", ID: "u1", Name: "Grace"} },
		Paths:    []string{"/admin/"},
		Skip:     regexp.MustCompile(`mark-read`),
	})
	a := apptest.New(t,
		apptest.WithConfig(config.M{"app": config.M{"name": "test"}}),
		apptest.WithRoutes(func(a app.App) {
			ok := func(c app.Context) error { return c.JSON(app.M{"ok": true}) }
			a.Router().Put("/admin/boards/{board}", trail, ok)
			a.Router().Post("/admin/boards/{board}/archive", trail, ok)
			a.Router().Post("/admin/boards/{board}/mark-read", trail, ok)
			a.Router().Get("/admin/boards/{board}", trail, ok)
			a.Router().Post("/admin/boards", trail, func(c app.Context) error {
				return c.SetStatus(http.StatusUnprocessableEntity).JSON(app.M{"message": "invalid"})
			})
			a.Router().Post("/public/votes", trail, ok)
		}),
	)

	a.Put("/admin/boards/b1").JSON(map[string]any{"name": "Bugs", "api_key": "sk_live_1", "password": "x"}).Send().AssertStatus(200)
	a.Post("/admin/boards/b1/archive").Send().AssertStatus(200)
	a.Post("/admin/boards/b1/mark-read").Send().AssertStatus(200)
	a.Get("/admin/boards/b1").Send().AssertStatus(200)
	a.Post("/admin/boards").JSON(map[string]any{"name": "Nope"}).Send().AssertStatus(422)
	a.Post("/public/votes").Send().AssertStatus(200)

	entries, _ := store.List(t.Context(), audit.Query{Scope: "acme"})
	if len(entries) != 2 {
		t.Fatalf("entries = %+v; want the update and the archive only", entries)
	}
	archive, update := entries[0], entries[1]
	if update.Action != "boards.update" || update.Subject != (audit.Subject{Type: "board", ID: "b1", Label: "Bugs"}) ||
		update.Actor.Name != "Grace" || update.Metadata["route"] != "PUT /admin/boards/{board}" {
		t.Errorf("update = %+v", update)
	}
	fields, _ := update.Metadata["fields"].(map[string]any)
	if fields["name"] != "Bugs" || fields["api_key"] != nil || fields["password"] != nil {
		t.Errorf("fields = %v; want the name, and no key or password", fields)
	}
	if archive.Action != "boards.archive" {
		t.Errorf("archive action = %q", archive.Action)
	}
}

func TestActionName(t *testing.T) {
	for route, want := range map[string][2]string{
		"boards.delete":               {"DELETE", "/admin/boards/{board}"},
		"settings.webhooks.create":    {"POST", "/admin/settings/webhooks"},
		"feedback.status":             {"PATCH", "/admin/feedback/{slug}/status"},
		"support.conversations.close": {"POST", "/api/v1/admin/support/conversations/{conversation}/close"},
	} {
		if got := audit.ActionName(want[0], want[1]); got != route {
			t.Errorf("%s %s: %q, want %q", want[0], want[1], got, route)
		}
	}
}

// A record is typed by its param's own name, or, for a generic {slug} or
// {id}, by the collection word before it, made singular properly.
func TestTheSubjectIsTypedByItsParam(t *testing.T) {
	store := audit.NewMemoryStore()
	trail := audit.Middleware(audit.MiddlewareOptions{StoreFor: func(app.App) (audit.Store, error) { return store, nil }})
	a := apptest.New(t,
		apptest.WithConfig(config.M{"app": config.M{"name": "test"}}),
		apptest.WithRoutes(func(a app.App) {
			ok := func(c app.Context) error { return c.JSON(app.M{"ok": true}) }
			a.Router().Delete("/admin/categories/{category}", trail, ok)
			a.Router().Delete("/admin/feedback/{slug}", trail, ok)
			a.Router().Delete("/admin/statuses/{id}", trail, ok)
			a.Router().Delete("/admin/categories/{id}/archive", trail, ok)
		}),
	)
	for _, path := range []string{"/admin/categories/c1", "/admin/feedback/dark-mode", "/admin/statuses/s1"} {
		a.Delete(path).Send().AssertStatus(200)
	}
	entries, _ := store.List(t.Context(), audit.Query{})
	got := map[string]string{}
	for _, entry := range entries {
		got[entry.Subject.ID] = entry.Subject.Type
	}
	for id, want := range map[string]string{"c1": "category", "dark-mode": "feedback", "s1": "status"} {
		if got[id] != want {
			t.Errorf("%s typed %q, want %q", id, got[id], want)
		}
	}
}
