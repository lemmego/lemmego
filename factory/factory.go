// Package factory makes model values for tests from one definition per
// model, with variants, and saves them through whatever writes the
// application's rows.
//
// A factory is a function from a Faker to a value — the factory method —
// stored once, at package level:
//
//	// internal/factories/post.go
//	var Post = factory.New(func(f *fake.Faker) models.Post {
//	    return models.Post{Title: f.Sentence(4), Body: f.Paragraph(), Published: true}
//	})
//	var Draft = factory.Set(func(p *models.Post) { p.Published = false })
//
// Each value is made fresh from the definition, and states change that copy
// only, so nothing is shared between rows. With derives a factory with
// states of its own and leaves the original as it was:
//
//	var Drafts = factories.Post.With(factories.Draft)
//
// apptest runs them, with the App's Faker (seeded from the test's name) and
// its database:
//
//	author := a.Create(factories.User)
//	posts := a.CreateMany(3, factories.Post, factories.Draft,
//	    factory.For(&author, func(p *models.Post, u *models.User) { p.UserID = u.ID }))
//	unsaved := a.Make(factories.Post) // never touches the database
//
// Outside apptest — a seeder, a command — Make and Create take the Faker
// and the context themselves.
//
// Relations are linked by a function you write (For, ForNew, Has), never
// discovered: the link says which field holds the key, so nothing has to
// guess it from names and nothing guesses wrong.
//
// Rows are saved by a Persister. The ORM connector registers one that
// inserts with orm.Create, joining the transaction the context carries; the
// GORM and Bun connectors register theirs. An application with a store of
// its own registers its own Persister, or passes one with WithPersister.
package factory

import (
	"context"
	"errors"
	"fmt"

	"lemmego.org/app"
	"lemmego.org/ctxkey"
	"lemmego.org/fake"
)

// Persister saves one value a factory made: value is a pointer to the
// model, which Persist may change — a generated key written back.
//
// It is the one extension point: a store the application writes rows
// through implements it in a few lines.
//
//	type gormPersister struct{ db *gorm.DB }
//
//	func (p gormPersister) Persist(ctx context.Context, value any) error {
//	    return p.db.WithContext(ctx).Create(value).Error
//	}
type Persister interface {
	Persist(ctx context.Context, value any) error
}

// PersisterFunc is a function that is a Persister.
type PersisterFunc func(ctx context.Context, value any) error

// Persist calls fn.
func (fn PersisterFunc) Persist(ctx context.Context, value any) error { return fn(ctx, value) }

// ErrNoPersister reports a Create whose context reaches no Persister: none
// set with WithPersister, and none registered by the application's
// connector.
var ErrNoPersister = errors.New("factory: no persister in this context: " +
	"boot the application with its database connector, register a factory.Persister, or use factory.WithPersister")

var persisterKey = ctxkey.New("factory.persister")

// WithPersister returns a copy of ctx whose Creates save through p, in place
// of the one the application registered.
func WithPersister(ctx context.Context, p Persister) context.Context {
	return context.WithValue(ctx, persisterKey, p)
}

// PersisterFrom returns the Persister a Create made with ctx saves through:
// the one WithPersister set, or else the one the context's application
// registered (a connector does, at boot).
func PersisterFrom(ctx context.Context) (Persister, bool) {
	if p, ok := ctx.Value(persisterKey).(Persister); ok && p != nil {
		return p, true
	}
	if a, ok := app.FromContext(ctx); ok {
		if p, ok := app.Lookup[Persister](a); ok && p != nil {
			return p, true
		}
	}
	return nil, false
}

// Register makes p the application's Persister unless one is registered
// already, as the connectors do from Provide:
//
//	_, err := factory.Register(p, factory.PersisterFunc(save))
//
// It costs the application one entry in its container at boot, and nothing
// per request.
func Register(p *app.ProviderContext, persister Persister) (bool, error) {
	return p.RegisterIfAbsent[Persister](persister)
}

// Factory makes values of one model type from its definition and states.
// Make one with New; the zero value makes nothing.
type Factory[T any] struct{ d *definition }

// State is a change applied to each value a factory makes: Set, Sequence,
// For, ForNew, Has and After make them.
type State[T any] struct{ s state }

// New stores define as the factory for T. define is called once for each
// value made, with the Faker of the test (or seeder) making it.
func New[T any](define func(f *fake.Faker) T) Factory[T] {
	return Factory[T]{d: &definition{build: func(f *fake.Faker) any {
		v := define(f)
		return &v
	}}}
}

// With returns a factory that applies states after this one's own, leaving
// this one unchanged.
func (f Factory[T]) With(states ...State[T]) Factory[T] {
	return Factory[T]{d: f.d.with(unwrap(states))}
}

// Set is a state that changes each value with change.
func Set[T any](change func(v *T)) State[T] {
	return State[T]{s: state{set: func(_ *run, v any) error {
		change(v.(*T))
		return nil
	}}}
}

// Sequence is a state that numbers the values it is applied to, 1, 2, 3 …
// across the test (the Faker), so two Creates never reuse a number:
//
//	var Numbered = factory.Sequence(func(p *models.Post, n int) {
//	    p.Title = fmt.Sprintf("Post %d", n)
//	})
func Sequence[T any](change func(v *T, n int)) State[T] {
	key := new(byte) // this sequence's own counter on each Faker
	return State[T]{s: state{set: func(r *run, v any) error {
		change(v.(*T), r.faker.Sequence(key))
		return nil
	}}}
}

// For links each value to parent, an existing row, with link — typically
// setting a foreign key:
//
//	factory.For(&author, func(p *models.Post, u *models.User) { p.UserID = u.ID })
func For[T, P any](parent *P, link func(v *T, parent *P)) State[T] {
	return State[T]{s: state{set: func(_ *run, v any) error {
		link(v.(*T), parent)
		return nil
	}}}
}

// ForNew makes a parent from its factory for each value, and links them with
// link: created first when the value is created, made unsaved when the value
// is only made.
//
//	factory.ForNew(factories.User, func(p *models.Post, u *models.User) { p.UserID = u.ID })
func ForNew[T, P any](parent Factory[P], link func(v *T, parent *P), states ...State[P]) State[T] {
	extra := unwrap(states)
	return State[T]{s: state{set: func(r *run, v any) error {
		made, err := r.one(parent.d, extra)
		if err != nil {
			return fmt.Errorf("factory: the parent: %w", err)
		}
		link(v.(*T), made.(*P))
		return nil
	}}}
}

// Has creates n children from their factory once each value is created,
// linked to it with link. A Make makes no children: they would have nothing
// saved to point at.
//
//	factory.Has(3, factories.Comment, func(c *models.Comment, p *models.Post) { c.PostID = p.ID })
func Has[T, C any](n int, child Factory[C], link func(child *C, v *T), states ...State[C]) State[T] {
	extra := unwrap(states)
	return State[T]{s: state{after: func(r *run, v any) error {
		parent := v.(*T)
		linked := append([]state{{set: func(_ *run, c any) error {
			link(c.(*C), parent)
			return nil
		}}}, extra...)
		for i := 0; i < n; i++ {
			if _, err := r.one(child.d, linked); err != nil {
				return fmt.Errorf("factory: child %d of %d: %w", i+1, n, err)
			}
		}
		return nil
	}}}
}

// After runs fn once each value is created — saved, with its generated key —
// for work a definition cannot do: attaching a role, writing a file. A Make
// does not run it.
func After[T any](fn func(ctx context.Context, v *T) error) State[T] {
	return State[T]{s: state{after: func(r *run, v any) error {
		return fn(r.ctx, v.(*T))
	}}}
}

// Make makes one value from the factory and states, without saving it.
func Make[T any](f *fake.Faker, factory Factory[T], states ...State[T]) T {
	return *(makeOne(f, factory.d, unwrap(states)).(*T))
}

// MakeMany makes n values, without saving them.
func MakeMany[T any](f *fake.Faker, n int, factory Factory[T], states ...State[T]) []T {
	extra := unwrap(states)
	out := make([]T, max(n, 0))
	for i := range out {
		out[i] = *(makeOne(f, factory.d, extra).(*T))
	}
	return out
}

// Create makes one value and saves it through the context's Persister,
// returning it as saved — its generated key filled in.
func Create[T any](ctx context.Context, f *fake.Faker, factory Factory[T], states ...State[T]) (T, error) {
	v, err := createOne(ctx, f, factory.d, unwrap(states))
	if err != nil {
		var zero T
		return zero, err
	}
	return *(v.(*T)), nil
}

// CreateMany makes and saves n values, one at a time, stopping at the first
// that fails.
func CreateMany[T any](ctx context.Context, f *fake.Faker, n int, factory Factory[T], states ...State[T]) ([]T, error) {
	extra := unwrap(states)
	out := make([]T, 0, max(n, 0))
	for i := 0; i < n; i++ {
		v, err := createOne(ctx, f, factory.d, extra)
		if err != nil {
			return out, fmt.Errorf("factory: value %d of %d: %w", i+1, n, err)
		}
		out = append(out, *(v.(*T)))
	}
	return out, nil
}

func unwrap[T any](states []State[T]) []state {
	if len(states) == 0 {
		return nil
	}
	out := make([]state, len(states))
	for i, s := range states {
		out[i] = s.s
	}
	return out
}
