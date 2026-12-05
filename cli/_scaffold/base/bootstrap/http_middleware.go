package bootstrap

import (
	"lemmego.org/api/app"
	"lemmego.org/api/middleware"
)

func LoadHTTPMiddlewares() []app.HTTPMiddleware {
	return []app.HTTPMiddleware{
		middleware.Recoverer(),
		middleware.RequestLogger(),
		middleware.MethodOverride,
	}
}
