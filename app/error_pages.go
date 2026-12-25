package app

import (
	"log/slog"
	"net/http"
	"sync/atomic"

	"lemmego.org/shared"
)

// ErrorPage renders the HTML page for an error status, reporting whether
// it had one. lemmego.org/res registers one that renders
// templates/<status>.page.gohtml — 401, 403, 404, 419 and 500 ship with
// every project — so a project that imports res, as cmd/app/main.go does
// to load its templates, has error pages without an error map.
type ErrorPage func(c Context, status int, message string) (rendered bool, err error)

var errorPage atomic.Pointer[ErrorPage]

// RegisterErrorPages makes page the renderer of HTML error pages for every
// application in the process. lemmego.org/res calls it from init; register
// another to render error pages some other way.
func RegisterErrorPages(page ErrorPage) {
	if page == nil {
		errorPage.Store(nil)
		return
	}
	errorPage.Store(&page)
}

// renderError is the built-in answer for an error with a status, used when
// the application's error map has no entry for it:
//
//  1. an Inertia request is redirected back (303) with the message under
//     the "message" key of the errors the next page receives, because an
//     Inertia client accepts only a page or a redirect;
//  2. a request that wants HTML gets the status's error page when one is
//     registered and exists (see ErrorPage), and plain text otherwise;
//  3. anything else gets {"message": …} as JSON, or plain text, as
//     Ctx.Error answers.
//
// Each status can be answered differently through the error map: an entry
// for app.ErrNotFound replaces the 404 answer, and so on.
func (a *application) renderError(c *Ctx, status int, err error) {
	message := err.Error()
	if c.isInertia() {
		c.PutSession("errors", shared.ValidationErrors{"message": {message}})
		c.SetStatus(http.StatusSeeOther)
		if c.Back() == nil {
			return
		}
		c.status = 0
	}
	// HTML first: a browser's Accept ends in */*, which also reads as
	// wanting JSON.
	if c.WantsHTML() {
		if page := errorPage.Load(); page != nil {
			rendered, renderErr := (*page)(c, status, message)
			if rendered {
				if renderErr != nil {
					slog.Error("rendering the error page failed", "status", status, "error", renderErr)
				}
				return
			}
		}
	}
	_ = c.Error(status, err)
}
