package repos

import (
	"github.com/uptrace/bun"

	"lemmego.org/api/app"
)

func getDB(a app.App) *bun.DB {
	return app.Get[*bun.DB](a)
}
