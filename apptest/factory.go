package apptest

import (
	"lemmego.org/factory"
	"lemmego.org/fake"
)

// WithSeed seeds this App's Faker with seed instead of the hash of the
// test's name — to reproduce values a failure printed, or to pin them while
// a test is renamed.
func WithSeed(seed uint64) Option {
	return func(o *options) { o.seed = &seed }
}

// Faker is this App's Faker, which its factories draw from: seeded from the
// test's name (or WithSeed), so a test makes the same values on every run
// and every machine, and Unique and the sequences are scoped to this App.
// Past and Future count from the App's clock, so with it frozen they repeat
// too.
func (a *App) Faker() *fake.Faker {
	if a.faker == nil {
		seed := fake.SeedOf(a.t.Name())
		if a.seed != nil {
			seed = *a.seed
		}
		a.faker = fake.New(seed)
		a.faker.SetClock(a.Clock())
	}
	return a.faker
}

// Make makes one value from the factory and states, with this App's Faker,
// and saves nothing:
//
//	draft := a.Make(factories.Post, factories.Draft)
func (a *App) Make[T any](f factory.Factory[T], states ...factory.State[T]) T {
	return factory.Make(a.Faker(), f, states...)
}

// MakeMany makes n values, and saves nothing.
func (a *App) MakeMany[T any](n int, f factory.Factory[T], states ...factory.State[T]) []T {
	return factory.MakeMany(a.Faker(), n, f, states...)
}

// Create makes one value and saves it in the application's database —
// through the persister its connector registered — returning it as saved,
// its generated key filled in. A failure fails the test.
//
//	author := a.Create(factories.User)
//	post := a.Create(factories.Post, factory.For(&author, func(p *models.Post, u *models.User) { p.UserID = u.ID }))
func (a *App) Create[T any](f factory.Factory[T], states ...factory.State[T]) T {
	a.t.Helper()
	v, err := factory.Create(a.Ctx(), a.Faker(), f, states...)
	if err != nil {
		a.t.Fatalf("apptest: Create: %v (faker seed %d)", err, a.Faker().SeedValue())
	}
	return v
}

// CreateMany makes and saves n values. A failure fails the test.
func (a *App) CreateMany[T any](n int, f factory.Factory[T], states ...factory.State[T]) []T {
	a.t.Helper()
	v, err := factory.CreateMany(a.Ctx(), a.Faker(), n, f, states...)
	if err != nil {
		a.t.Fatalf("apptest: CreateMany: %v (faker seed %d)", err, a.Faker().SeedValue())
	}
	return v
}
