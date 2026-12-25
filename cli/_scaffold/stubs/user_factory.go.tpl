package factories

import (
	"lemmego.org/factory"
	"lemmego.org/fake"

	"{{.ModuleName}}/internal/models"
)

// User makes models.User values for tests — a.Make(factories.User) unsaved,
// a.Create(factories.User) saved — each from a fresh definition, its values
// drawn from the test's seeded Faker, so a test makes the same users on every
// run. The model's BeforeCreate hashes the password as it does for a
// registration, so a created user signs in with "password".
//
// Add variants beside it, and pass them after the factory:
//
//	var Unnamed = factory.Set(func(u *models.User) { u.Name = "" })
//	a.Create(factories.User, factories.Unnamed)
//
// `lemmego gen factory <Model>` scaffolds one for another model.
var User = factory.New(func(f *fake.Faker) models.User {
	return models.User{
		Name:     f.Name(),
		Email:    f.Unique().Email(),
		Password: "password",
	}
})
