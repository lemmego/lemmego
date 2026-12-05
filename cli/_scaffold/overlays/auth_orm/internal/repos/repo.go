package repos

import (
	"lemmego.org/api/app"
	"lemmego.org/orm"
)

func getDB(a app.App) *orm.DB {
	return app.Get[*orm.DB](a)
}
