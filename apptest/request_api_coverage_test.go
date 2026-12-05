package apptest

import (
	"io"
	"net/http"
	"testing"

	"lemmego.org/app"
)

func TestRequestBuildersSendRawHeadersInertiaAndAllMethods(t *testing.T) {
	a := New(t, WithRoutes(func(a app.App) {
		echo := func(c app.Context) error {
			body, err := io.ReadAll(c.Request().Body)
			if err != nil {
				return err
			}
			return c.JSON(app.M{
				"method":  c.Request().Method,
				"body":    string(body),
				"header":  c.Header("X-Probe"),
				"inertia": c.Header("X-Inertia"),
				"version": c.Header("X-Inertia-Version"),
			})
		}
		a.Router().Get("/probe", echo)
		a.Router().Put("/probe", echo)
		a.Router().Patch("/probe", echo)
		a.Router().Delete("/probe", echo)
	}))

	a.Put("/probe").Raw([]byte("raw payload")).Header("X-Probe", "raw").Send().
		AssertJSONPath("method", http.MethodPut).
		AssertJSONPath("body", "raw payload").
		AssertJSONPath("header", "raw")

	a.Patch("/probe").Form(map[string]string{"mode": "patch"}).Send().
		AssertJSONPath("method", http.MethodPatch)

	a.Delete("/probe").Send().AssertJSONPath("method", http.MethodDelete)

	a.Get("/probe").Inertia().Send().
		AssertJSONPath("inertia", "true").
		AssertJSONPath("version", "")

	a.Get("/probe").InertiaVersion("assets-v2").Send().
		AssertJSONPath("inertia", "").
		AssertJSONPath("version", "assets-v2")

	ctx := a.Ctx()
	if err := ctx.Err(); err != nil {
		t.Fatalf("new App context is already cancelled: %v", err)
	}
}
