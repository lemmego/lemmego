package authz

import (
	"sync"

	"lemmego.org/app"
)

// Ability is a rule held as a value: the name it is known by, and the check,
// typed for the user U and the resource R it is about.
//
//	var PostUpdate = authz.Define("post.update",
//	    func(c app.Context, user *models.User, post *models.Post) authz.Decision {
//	        if post.UserID == user.ID {
//	            return authz.Allow()
//	        }
//	        return authz.Deny("you can only edit your own posts")
//	    })
//
//	if err := policies.PostUpdate.Authorize(c, post); err != nil {
//	    return err // 403, or 401 for nobody
//	}
//
// Handing it anything but an R does not compile, and a check does not look
// its rule up by name. Everything else is what a registered ability gets:
// the registry's Before hooks run first, its observers see the decision, an
// anonymous request is refused before the rule, and the name still works
// wherever a string is wanted — authz.Can(c, "post.update", post),
// authz.Gated, authz.Owns, Abilities.
type Ability[U, R any] struct {
	name string
	rule rule
}

// GateAbility is an Ability with no resource: "post.create",
// "admin.access".
type GateAbility[U any] struct {
	name string
	rule rule
}

// Define defines an ability on resource type R, to be held in a
// package-level variable.
//
// It records the ability for every registry in the process, so it needs no
// registration in Provider.Policies, and a second definition of the name —
// or a Register or Gate under it — panics, at init or at boot, where a panic
// is a clear message rather than a rule enforced on some days and not
// others. Define once, at package level; inside a function that runs twice
// it panics the second time.
func Define[U, R any](name string, check func(c app.Context, user U, res R) Decision) *Ability[U, R] {
	a := &Ability[U, R]{name: name, rule: resourceRule[U, R](name, check)}
	define(name, a.rule)
	return a
}

// DefineGate defines an ability with no resource.
func DefineGate[U any](name string, check func(c app.Context, user U) Decision) *GateAbility[U] {
	g := &GateAbility[U]{name: name, rule: gateRule(check)}
	define(name, g.rule)
	return g
}

// Name is the ability's name, for an API that takes one: authz.Gated,
// authz.Owns.
func (a *Ability[U, R]) Name() string { return a.name }

// Can reports whether the request may do this to resource.
func (a *Ability[U, R]) Can(c app.Context, resource R) bool {
	return a.Explain(c, resource).Allowed
}

// Explain is Can with the reason.
func (a *Ability[U, R]) Explain(c app.Context, resource R) Decision {
	return explainRule(c, a.name, a.rule, resource, true)
}

// Authorize returns nil, or the 403 — 401 for an anonymous request — that a
// handler returns as it is.
func (a *Ability[U, R]) Authorize(c app.Context, resource R) error {
	return asError(c, a.Explain(c, resource))
}

// Name is the ability's name, for an API that takes one: authz.Gated.
func (g *GateAbility[U]) Name() string { return g.name }

// Allowed reports whether the request may do this.
func (g *GateAbility[U]) Allowed(c app.Context) bool { return g.Explain(c).Allowed }

// Explain is Allowed with the reason.
func (g *GateAbility[U]) Explain(c app.Context) Decision {
	return explainRule(c, g.name, g.rule, nil, false)
}

// Authorize returns nil, or the 403 — 401 for an anonymous request — that a
// handler returns as it is.
func (g *GateAbility[U]) Authorize(c app.Context) error { return asError(c, g.Explain(c)) }

// defined holds the abilities Define recorded, shared by every registry in
// the process. Written at init, read by a string lookup that a registry's
// own rules did not answer.
var defined = struct {
	sync.RWMutex
	rules map[string]rule
}{rules: map[string]rule{}}

func define(name string, rl rule) {
	if name == "" {
		panic("authz: an ability needs a name")
	}
	defined.Lock()
	defer defined.Unlock()
	if _, taken := defined.rules[name]; taken {
		panic("authz: ability " + name + " is already defined")
	}
	defined.rules[name] = rl
}

func definedRule(name string) (rule, bool) {
	defined.RLock()
	defer defined.RUnlock()
	rl, ok := defined.rules[name]
	return rl, ok
}

func definedNames() []string {
	defined.RLock()
	defer defined.RUnlock()
	names := make([]string, 0, len(defined.rules))
	for name := range defined.rules {
		names = append(names, name)
	}
	return names
}

// explainRule decides a defined ability against the request's registry. Not
// generic, so an Ability's methods compile to a call.
func explainRule(c app.Context, name string, rl rule, resource any, hasResource bool) Decision {
	registry, ok := Get(c.App())
	if !ok {
		return Deny(ErrNoRegistry.Error())
	}
	return registry.decideRule(c, name, rl, true, resource, hasResource)
}
