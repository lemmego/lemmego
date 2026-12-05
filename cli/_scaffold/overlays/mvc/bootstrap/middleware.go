package bootstrap

import (
	"lemmego.org/api/app"
	"lemmego.org/api/middleware"
)

func LoadMiddlewares() []app.Handler {
	return []app.Handler{
		middleware.VerifyCSRF(&middleware.CSRFOpts{ExcludePatterns: []string{"/api/.*"}}),
	}
}
