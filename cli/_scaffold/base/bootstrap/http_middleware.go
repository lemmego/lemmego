package bootstrap

import (
	"lemmego.org/app"
	"lemmego.org/middleware"
)

func LoadHTTPMiddlewares() []app.HTTPMiddleware {
	return []app.HTTPMiddleware{
		middleware.Recoverer(),
		middleware.RequestLogger(),
		middleware.MethodOverride,
	}
}
