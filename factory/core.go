package factory

import (
	"context"
	"errors"

	"lemmego.org/fake"
)

// What follows names no T: a factory's generic surface is a few one-line
// forwards, and everything they forward to is compiled once, however many
// models have a factory.

// definition is a factory: how to build a value, and the states it applies
// to each one. It is never changed once made; with returns a new one.
type definition struct {
	build  func(*fake.Faker) any // returns a pointer to a new value
	states []state
}

// state changes a value before it is saved (set) or acts on it once it is
// (after). v is a pointer to the value.
type state struct {
	set   func(r *run, v any) error
	after func(r *run, v any) error
}

// run is one Make or Create: the Faker the values are drawn from, and for a
// Create the context and the Persister that saves them.
type run struct {
	ctx     context.Context
	faker   *fake.Faker
	persist Persister // nil for a Make
}

func (d *definition) with(states []state) *definition {
	if d == nil {
		return nil
	}
	next := &definition{build: d.build, states: make([]state, 0, len(d.states)+len(states))}
	next.states = append(append(next.states, d.states...), states...)
	return next
}

var errNoDefinition = errors.New("factory: the factory has no definition; make it with factory.New")

// one makes a value from d with the definition's states and then extra, and
// for a Create saves it and runs the after states.
func (r *run) one(d *definition, extra []state) (any, error) {
	if d == nil || d.build == nil {
		return nil, errNoDefinition
	}
	v := d.build(r.faker)
	for _, states := range [2][]state{d.states, extra} {
		for _, s := range states {
			if s.set == nil {
				continue
			}
			if err := s.set(r, v); err != nil {
				return nil, err
			}
		}
	}
	if r.persist == nil {
		return v, nil
	}
	if err := r.persist.Persist(r.ctx, v); err != nil {
		return nil, err
	}
	for _, states := range [2][]state{d.states, extra} {
		for _, s := range states {
			if s.after == nil {
				continue
			}
			if err := s.after(r, v); err != nil {
				return nil, err
			}
		}
	}
	return v, nil
}

// makeOne is a Make: nothing it does can fail but a missing definition,
// which is a mistake in the test and panics as one.
func makeOne(f *fake.Faker, d *definition, extra []state) any {
	v, err := (&run{faker: fakerOrPanic(f)}).one(d, extra)
	if err != nil {
		panic(err)
	}
	return v
}

func createOne(ctx context.Context, f *fake.Faker, d *definition, extra []state) (any, error) {
	persist, ok := PersisterFrom(ctx)
	if !ok {
		return nil, ErrNoPersister
	}
	return (&run{ctx: ctx, faker: fakerOrPanic(f), persist: persist}).one(d, extra)
}

func fakerOrPanic(f *fake.Faker) *fake.Faker {
	if f == nil {
		panic("factory: a nil *fake.Faker; use fake.New(seed), or apptest's a.Faker()")
	}
	return f
}
