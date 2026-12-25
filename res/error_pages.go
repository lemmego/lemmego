package res

import (
	"strconv"

	"lemmego.org/app"
)

func init() { app.RegisterErrorPages(ErrorPage) }

// ErrorPage renders templates/<status>.page.gohtml — 404.page.gohtml for a
// 404 — with "title" (the status), "message" and "status", when the loaded
// templates have one. It is the application's built-in HTML answer for an
// error with a status, registered when this package is imported; see
// app.ErrorPage. Every project ships 401, 403, 404, 419 and 500 pages, and
// adding templates/429.page.gohtml gives 429 one too.
func ErrorPage(c app.Context, status int, message string) (bool, error) {
	name := strconv.Itoa(status) + ".page.gohtml"
	templateCacheMu.RLock()
	_, ok := templateCache[name]
	templateCacheMu.RUnlock()
	if !ok {
		return false, nil
	}
	c.SetStatus(status)
	return true, c.Render(NewTemplate(c, name).WithData(map[string]any{
		"title": strconv.Itoa(status), "message": message, "status": status,
	}))
}
