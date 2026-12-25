package inertia_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/inertia"
	sessionprovider "lemmego.org/providers/session"
	"lemmego.org/res"
)

func flashProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":                     "module example.com/app\n",
		"resources/views/root.html":  `<!doctype html><html><body>{{ .inertia }}</body></html>`,
		"public/build/manifest.json": `{}`,
		"templates/notice.page.gohtml": `<p class="flash">{{ .flash.success }}</p>` +
			`<p class="handler">{{ .notice }}</p>`,
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func flashApp(t *testing.T, routes func(a app.App)) *apptest.App {
	t.Helper()
	dir := flashProject(t)
	if err := res.LoadTemplates(filepath.Join(dir, "templates")); err != nil {
		t.Fatal(err)
	}
	return apptest.New(t,
		apptest.WithProjectRoot(dir),
		apptest.WithEnv(map[string]string{"SESSION_DRIVER": "memory"}),
		apptest.WithProviders(&sessionprovider.Provider{}, &inertia.Provider{}),
		apptest.WithRoutes(routes),
	)
}

// c.Flash keeps a value for the next request and only that one: an Inertia
// page receives it as page.flash, whether the handler redirected with
// inertia.Redirect — which now returns an error to return — or with
// c.Redirect. Before c.Flash, an Inertia flash took
// c.SetRequest(req.WithContext(inertia.SetFlashValue(…))).
func TestFlashReachesTheNextInertiaPageOnce(t *testing.T) {
	a := flashApp(t, func(a app.App) {
		a.Router().Post("/posts", func(c app.Context) error {
			c.Flash("success", "Post saved")
			return inertia.Redirect(c, "/posts")
		})
		a.Router().Post("/drafts", func(c app.Context) error {
			c.Flash("success", "Draft saved")
			return c.Redirect("/posts")
		})
		a.Router().Get("/posts", func(c app.Context) error {
			return inertia.Respond(c, "Posts", nil)
		})
	})

	a.Post("/posts").Inertia().Send().AssertStatus(302).AssertRedirect("/posts")
	a.Get("/posts").Inertia().Send().AssertStatus(200).AssertJSONPath("flash.success", "Post saved")
	a.Get("/posts").Inertia().Send().AssertStatus(200).AssertJSONPathAbsent("flash.success")

	a.Post("/drafts").Inertia().Send().AssertRedirect("/posts")
	a.Get("/posts").Inertia().Send().AssertJSONPath("flash.success", "Draft saved")
}

// A flash lasts one request even when that request does not read it, and
// SetFlashValue before inertia.Redirect still flashes, through the same
// session key.
func TestFlashLastsOneRequestAndSetFlashValueStillWorks(t *testing.T) {
	a := flashApp(t, func(a app.App) {
		a.Router().Post("/legacy", func(c app.Context) error {
			c.SetRequest(c.Request().WithContext(inertia.SetFlashValue(c.Request().Context(), "info", "Old way")))
			return inertia.Redirect(c, "/page")
		})
		a.Router().Get("/elsewhere", func(c app.Context) error { return c.Text([]byte("ok")) })
		a.Router().Get("/page", func(c app.Context) error { return inertia.Respond(c, "Page", nil) })
	})

	a.Post("/legacy").Inertia().Send().AssertRedirect("/page")
	a.Get("/page").Inertia().Send().AssertJSONPath("flash.info", "Old way")

	a.Post("/legacy").Inertia().Send().AssertRedirect("/page")
	a.Get("/elsewhere").Send().AssertStatus(200)
	a.Get("/page").Inertia().Send().AssertJSONPathAbsent("flash.info")

	// A favicon or a prefetch fetched in between leaves it for the page.
	a.Post("/legacy").Inertia().Send().AssertRedirect("/page")
	a.Get("/elsewhere").Header("Sec-Fetch-Dest", "image").Send().AssertStatus(200)
	a.Get("/elsewhere").Header("Purpose", "prefetch").Send().AssertStatus(200)
	a.Get("/page").Inertia().Send().AssertJSONPath("flash.info", "Old way")
}

// A server-rendered page reads the flash as .flash in a res template and with
// c.Flashed in the handler, as often as it likes, on the next request only.
func TestFlashReachesTheNextHTMLPageOnce(t *testing.T) {
	var reads []string
	a := flashApp(t, func(a app.App) {
		a.Router().Post("/save", func(c app.Context) error {
			c.Flash("success", "Saved")
			return c.Redirect("/notice")
		})
		a.Router().Get("/notice", func(c app.Context) error {
			first, _ := c.Flashed[string]("success")
			second, _ := c.Flashed[string]("success")
			reads = append(reads, first+"|"+second)
			return c.Render(res.NewTemplate(c, "notice.page.gohtml").WithData(map[string]any{"notice": first}))
		})
	})

	a.Post("/save").Send().AssertStatus(302)
	a.Get("/notice").Send().AssertSee(`<p class="flash">Saved</p>`).AssertSee(`<p class="handler">Saved</p>`)
	a.Get("/notice").Send().AssertSee(`<p class="flash"></p>`)
	if len(reads) != 2 || reads[0] != "Saved|Saved" || reads[1] != "|" {
		t.Fatalf("c.Flashed read %q; want Saved twice on the first page and nothing on the second", reads)
	}
}

// FlashNow is this request's alone; Reflash carries a received flash across
// another redirect.
func TestFlashNowAndReflash(t *testing.T) {
	a := flashApp(t, func(a app.App) {
		a.Router().Get("/now", func(c app.Context) error {
			c.FlashNow("warning", "Heads up")
			return inertia.Respond(c, "Page", nil)
		})
		a.Router().Post("/save", func(c app.Context) error {
			c.Flash("success", "Saved")
			return c.Redirect("/hop")
		})
		a.Router().Get("/hop", func(c app.Context) error {
			c.Reflash()
			return c.Redirect("/page")
		})
		a.Router().Get("/page", func(c app.Context) error { return inertia.Respond(c, "Page", nil) })
	})

	a.Get("/now").Inertia().Send().AssertJSONPath("flash.warning", "Heads up")
	a.Get("/page").Inertia().Send().AssertJSONPathAbsent("flash.warning")

	a.Post("/save").Send().AssertRedirect("/hop")
	a.Get("/hop").Send().AssertRedirect("/page")
	a.Get("/page").Inertia().Send().AssertJSONPath("flash.success", "Saved")
}

// The redirects return an error, so a handler returns them, and the error is
// real: no Inertia provider, or nowhere to go.
func TestInertiaRedirectsReturnAnError(t *testing.T) {
	var noProvider, empty error
	a := apptest.New(t, apptest.WithRoutes(func(a app.App) {
		a.Router().Get("/a", func(c app.Context) error {
			noProvider = inertia.Redirect(c, "/b")
			return c.Text([]byte("done"))
		})
	}))
	a.Get("/a").Send()
	if !errors.Is(noProvider, inertia.ErrNotRegistered) {
		t.Fatalf("Redirect without the provider = %v; want ErrNotRegistered", noProvider)
	}

	b := flashApp(t, func(a app.App) {
		a.Router().Get("/a", func(c app.Context) error {
			empty = inertia.Redirect(c, "")
			return c.Text([]byte("done"))
		})
		a.Router().Get("/named", func(c app.Context) error { return inertia.RedirectRoute(c, "posts.show", 7) })
		a.Router().Get("/posts/{id}", func(c app.Context) error { return c.Text([]byte("post")) }).Name("posts.show")
	})
	b.Get("/a").Send()
	if empty == nil {
		t.Fatal("Redirect to an empty URL returned no error")
	}
	b.Get("/named").Send().AssertStatus(302).AssertRedirect("/posts/7")
}
