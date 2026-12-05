package bootstrap

import (
	"lemmego.org/app"
	"lemmego.org/middleware"
)

func LoadMiddlewares() []app.Handler {
	return []app.Handler{
		middleware.VerifyCSRF(&middleware.CSRFOpts{ExcludePatterns: []string{"/api/.*"}}),
	}
}
