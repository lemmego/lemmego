// Package generators is the set of code generators `lemmego generate` runs,
// and that a project's freshness test checks:
//
//	func TestGeneratedFilesFresh(t *testing.T) {
//		p, err := codegen.Open(".")
//		if err != nil {
//			t.Fatal(err)
//		}
//		if err := codegen.Check(p, generators.All()...); err != nil {
//			t.Fatal(err)
//		}
//	}
//
// Each generator owns the *_gen.go files whose header names it; see package
// codegen for the contract every one of them keeps.
package generators

import "lemmego.org/codegen"

// All returns every generator, sorted by name.
//
// This release ships none yet: the runner, `lemmego generate --check` and
// the freshness test are in place so that each generator that lands later is
// checked from its first file.
func All() []codegen.Generator {
	return nil
}

// Named returns the generators with the given names, in the order given, or
// an error naming one that does not exist.
func Named(names ...string) ([]codegen.Generator, error) {
	all := All()
	out := make([]codegen.Generator, 0, len(names))
	for _, name := range names {
		found := false
		for _, g := range all {
			if g.Name() == name {
				out = append(out, g)
				found = true
				break
			}
		}
		if !found {
			return nil, &UnknownError{Name: name, Known: knownNames(all)}
		}
	}
	return out, nil
}

// UnknownError is a generator name no generator has.
type UnknownError struct {
	Name  string
	Known []string
}

func (e *UnknownError) Error() string {
	if len(e.Known) == 0 {
		return "no generator is named " + e.Name + "; this release has none"
	}
	msg := "no generator is named " + e.Name + "; there are:"
	for _, k := range e.Known {
		msg += " " + k
	}
	return msg
}

func knownNames(gens []codegen.Generator) []string {
	names := make([]string, 0, len(gens))
	for _, g := range gens {
		names = append(names, g.Name())
	}
	return names
}
