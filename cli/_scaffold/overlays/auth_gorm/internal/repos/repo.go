package repos

import (
	"gorm.io/gorm"

	"lemmego.org/api/app"
)

func getDB(a app.App) *gorm.DB {
	return app.Get[*gorm.DB](a)
}
