package repos

import (
	"lemmego.org/app"
	"lemmego.org/orm"
)

func getDB(a app.App) *orm.DB {
	return app.Get[*orm.DB](a)
}
