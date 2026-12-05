package repos

import (
	"lemmego.org/gpa"
	gpabun "lemmego.org/gpa/adapters/bun"
)

func SQLRepo[T any](instanceName ...string) gpa.SQLRepository[T] {
	provider := gpa.MustGet[*gpabun.Provider](instanceName...)
	return provider.Repository[T]()
}
