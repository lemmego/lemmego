package middleware

import (
	"github.com/go-chi/chi/v5/middleware"
	"lemmego.org/app"
)

func Recoverer() app.HTTPMiddleware {
	return middleware.Recoverer
}
