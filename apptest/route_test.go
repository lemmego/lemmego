package apptest

import (
	"testing"

	"lemmego.org/app"
)

// A test requests a route by its name.
func TestRouteBuildsANamedRoutesPath(t *testing.T) {
	a := New(t, WithRoutes(func(a app.App) {
		a.Router().Get("/posts/{id}", func(c app.Context) error { return c.Text([]byte(c.Param("id"))) }).Name("posts.show")
	}))
	if got := a.Route("posts.show", 7); got != "/posts/7" {
		t.Fatalf(`Route("posts.show", 7) = %q`, got)
	}
	a.Get(a.Route("posts.show", 7)).Send().AssertStatus(200).AssertSee("7")
}
