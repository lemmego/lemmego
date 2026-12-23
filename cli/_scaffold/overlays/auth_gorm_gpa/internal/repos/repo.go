package repos

import (
	"lemmego.org/gpa"
	gpagorm "lemmego.org/gpa/adapters/gorm"
)

func SQLRepo[T any](instanceName ...string) gpa.MigratableRepository[T] {
	provider := gpa.MustGet[*gpagorm.Provider](instanceName...)
	return provider.Repository[T]()
}
