package repos

import (
	"lemmego.org/gpa"
	gpaorm "lemmego.org/gpa/adapters/orm"
)

func SQLRepo[T any](instanceName ...string) gpa.MigratableRepository[T] {
	provider := gpa.MustGet[*gpaorm.Provider](instanceName...)
	return provider.Repository[T]()
}
