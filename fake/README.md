# lemmego/fake

Plausible values for test data — names, emails, usernames, phones, companies,
URLs, words, sentences, paragraphs, slugs, numbers, UUIDs, times — from a
seeded source, so the same seed makes the same values on every machine.

```go
f := fake.New(fake.SeedOf(t.Name()))
user := models.User{Name: f.Name(), Email: f.Unique().Email()}
```

- apptest gives each App a Faker seeded from the test's name (`a.Faker()`;
  `apptest.WithSeed(n)` to pin another), and factories draw from it.
- Emails use `example.com`, `example.org` and `example.net`, reserved for
  examples, so mail sent by mistake reaches nobody; phone numbers are in the
  fictional 555-01 range.
- `f.Unique()` never hands out a value of one kind twice per Faker, numbering
  it after a few repeats rather than failing. `f.Sequence(key)` counts from 1
  per key.
- `Time(from, to)` depends only on the seed; `Past()` and `Future()` count
  from the clock — the system's, or the one `f.SetClock(c)` gives it, which
  apptest sets to the App's — so freeze it or use `Time` for anything a
  golden file holds.
- Changing the word lists changes every value drawn after them; a test pins
  one value so that is a decision rather than an accident.
