# lemmego/factory

Test data from one definition per model, with variants, saved through
whatever writes the application's rows.

```go
// internal/factories/post.go — `lemmego gen factory Post` scaffolds it once
var Post = factory.New(func(f *fake.Faker) models.Post {
    return models.Post{Title: f.Sentence(4), Body: f.Paragraph(), Published: true}
})
var Draft = factory.Set(func(p *models.Post) { p.Published = false })

// a test
a := testapp.New(t)
author := a.Create(factories.User)
drafts := a.CreateMany(3, factories.Post, factories.Draft,
    factory.For(&author, func(p *models.Post, u *models.User) { p.UserID = u.ID }))
unsaved := a.Make(factories.Post) // never touches the database
```

- The definition is called for each value, and states change that copy, so
  nothing is shared between rows. `f.With(states...)` derives a factory and
  leaves `f` as it was.
- States: `Set`, `Sequence` (1, 2, 3 … per test), `For` (an existing parent),
  `ForNew` (a parent made or created first), `Has` (children created after),
  `After` (once saved). Relations are linked by a function you write, never
  discovered.
- `Create` saves through a one-method `Persister`: the one `WithPersister`
  put in the context, or the one the application's connector registered —
  the ORM's (`orm.Create`, joining the context's transaction), GORM's or
  Bun's. Register your own with `factory.Register` from a provider.
- Outside apptest, `factory.Make(f, …)` and `factory.Create(ctx, f, …)` take
  the Faker (and the context) themselves — for a seeder.

`Factory[T]` has one method; the code it forwards to names no `T`, so a
factory per model adds little to a test binary's compile.
