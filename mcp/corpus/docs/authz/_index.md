---
title: Authorization (authz)
type: docs
prev: docs/session
next: docs/rbac/
weight: 111
sidebar:
  open: true
---

**Authorization (`authz`)** — what a user may do. Looking for signing users in?
See [Authentication (`auth`)](/docs/security/authentication).

`lemmego/authz` decides what a request is allowed to do. You define typed
abilities once and ask them per request.

It is separate from [`lemmego/auth`](/docs/security/authentication), which
establishes *who* is asking. Authorization answers *what they may do*, so an
application can authenticate without authorizing anything, and a policy can be
written against a request that something other than `lemmego/auth`
authenticated.

## Install

```shell
go get lemmego.org/authz
```

```go
func LoadProviders() []app.Provider {
    return []app.Provider{
        &ormconnector.Provider{},
        &authz.Provider{Policies: policies.Register},
    }
}
```

The provider holds the registry every check goes through. `Policies` is called
once at boot with it, for what is not an ability of its own — a
[`Before` hook](#granting-or-denying-everything-at-once), an observer, or an
ability registered by name.

## Define an ability

An ability is a package-level value: its name, and a policy taking the
context, the **typed** user and the **typed** resource.

```go
// internal/policies/policies.go
var LaunchUpdate = authz.Define("launch.update",
    func(c app.Context, u *models.User, l *models.Launch) authz.Decision {
        if l.UserID == u.ID {
            return authz.Allow()
        }
        return authz.Deny("only the author can edit a launch")
    })

var LaunchCreate = authz.DefineGate("launch.create", verifiedEmail)
```

Type parameters are inferred from the function signature. The reason on a
`Deny` travels with the decision, so a 403 can say something specific instead
of just "Forbidden".

`Define` records the ability for every registry in the process, so it needs no
registration. Defining a name twice — or registering it with `Register` as
well — panics at startup rather than enforcing one of the two depending on file
order, so define each ability once, at package level, never inside a function
that runs more than once.

## Check it in a handler

```go
if err := policies.LaunchUpdate.Authorize(c, launch); err != nil {
    return err
}
```

The returned error carries its own status, which the framework's error mapping
turns into **403** — or **401** when nobody is signed in, so an anonymous
visitor is prompted to sign in rather than told they are forbidden. Handing
`LaunchUpdate` anything but a `*models.Launch` does not compile.

### Ways to ask

| Call | Returns | Use when |
|---|---|---|
| `LaunchUpdate.Can(c, launch)` | `bool` | Deciding whether to render a button |
| `LaunchUpdate.Explain(c, launch)` | `Decision` | You want the reason |
| `LaunchUpdate.Authorize(c, launch)` | `error` | Guarding a write; return it |
| `LaunchCreate.Allowed(c)` | `bool` | Gate, in a template |
| `LaunchCreate.Authorize(c)` | `error` | Gate, guarding a write |

`Can` never fails the request, which makes it safe in a props builder:

```go
props["can_edit"] = policies.LaunchUpdate.Can(c, launch)
```

```go
type Decision struct {
    Allowed bool
    Reason  string
}

authz.Allow()
authz.Deny("only the author can edit a launch")
```

Without the provider, `Can` answers false and `Authorize` answers 500: a
missing registry is the application's mistake, not the reader's.

## Abilities by name

Every ability has a name, and the name works wherever a string is wanted:
`policies.LaunchCreate.Name()` for [route middleware](#authorize-from-the-route-table),
and the string functions — `authz.Authorize(c, "launch.update", launch)`,
`Can`, `Explain`, `Allowed`, `AuthorizeGate`, `ExplainGate`. An ability can
also be registered by name in `Policies`, which is how
[database-backed permissions](/docs/rbac/) arrive:

```go
func Register(r *authz.Registry) {
    authz.Register(r, "comment.delete", commentOwnerOrModerator)
    authz.Gate(r, "admin.access", isStaff)
}
```

|  | Define or register with | Ask with | Answers |
|---|---|---|---|
| **Resource** | `Define[U, R]`, `Register[U, R]` | `.Can`, `.Explain`, `.Authorize`; or `Can`, `Explain`, `Authorize` by name | "may you edit *this* launch" |
| **Gate** | `DefineGate[U]`, `Gate[U]` | `.Allowed`, `.Explain`, `.Authorize`; or `Allowed`, `ExplainGate`, `AuthorizeGate` by name | "may you create launches at all" |

The two are not interchangeable. Asking a resource ability through
`AuthorizeGate` is refused rather than passed a nil resource, because a policy
written to inspect a resource and handed none would answer for the wrong
reason. A name nobody defined or registered is refused too — a typo is a 403,
never a pass — which a defined ability's value cannot suffer from.

## Composing policies

```go
authz.OwnedBy[*models.User, *models.Launch](ownerID)  // compares ids, no query
authz.AnyOf(isOwner, isModerator)                     // first Allow wins
authz.AllOf(isOwner, isPublished)                     // first Deny wins
```

`OwnedBy` takes a function returning the owner's id as a string and compares
it to `auth.UserID`. It issues no query — the resource is already loaded — and
it refuses an empty identifier on either side, so an unsaved resource is never
owned by an anonymous visitor.

### Granting or denying everything at once

```go
authz.Before(r, func(c app.Context, u *models.User) (authz.Decision, bool) {
    if u.IsAdmin {
        return authz.Allow(), true   // true: this decision stands
    }
    return authz.Decision{}, false   // false: fall through to the policy
})
```

It goes in `Policies`, and it runs ahead of every ability, defined or
registered. The second return value works in both directions: a `Before` can
grant everything to an administrator, or deny everything during a read-only
maintenance window.

## Authorize from the route table

When the resource comes from a route parameter, use `Owns` instead of calling
`Authorize` in the handler. The middleware's load *is* the handler's load, so
the check costs one query per request rather than two:

```go
r.Put("/launch/{slug}",
    auth.Protected,
    authz.Owns(policies.LaunchUpdate.Name(), loadLaunchBySlug),
    handlers.UpdateLaunch,
)

func UpdateLaunch(c app.Context) error {
    launch, _ := authz.Resource[*models.Launch](c)   // already loaded
    …
}
```

A load error is returned unchanged, so a missing row becomes whatever your
repository's not-found maps to — usually a 404, which `authz` leaves alone.

`Gated` is the resourceless form, and goes after `auth.Protected`:

```go
r.Post("/launch", auth.Protected, authz.Gated(policies.LaunchCreate.Name()), handlers.CreateLaunch)
```

## Failure behaviour

| Situation | Result |
|---|---|
| Ability never registered | Denied, and logged — a typo cannot open a route |
| Provider not registered | **500**, not 403: the application is misconfigured, the caller did nothing wrong |
| Resource of the wrong type | Denied, with a reason naming both types. Never a panic |
| Typed nil subject (`(*User)(nil)`) | Treated as unauthenticated → 401 |
| Same ability registered twice | **Panics at boot** — one of the two policies would never run |

## Refusals in the reader's language

The five refusals this module produces itself are translatable. Mount its
messages:

```go
&i18nprovider.Provider{
    Supported: []string{"en", "fr"},
    Mount:     map[string]fs.FS{"authz": authz.Catalogue()},
}
```

and publish them to change the wording:

```shell
lemmego run publish --tags=authz-i18n
```

which writes `resources/lang/vendor/authz/en/errors.json`. Edit the keys you
care about; the rest still come from here.

Your own `Deny` reasons are untouched. `authz.Deny("only an owner can change
a circle")` keeps saying exactly that — a reason is looked up as a key first
and used verbatim when it is not one — so you opt in per rule by returning a
key instead.

The reasons that name an ability, like `no rule is registered for "launch.update"`,
stay in English deliberately: those are programming errors, and the reader
they are addressed to is you.

## Limitations

No roles or permissions tables, no ABAC, no policy caching. A policy is a Go
function over data you have already loaded. Once a rule needs its own storage
it belongs in your application, where it can be migrated and tested like any
other feature.

## Next steps

- [Roles and permissions](/docs/rbac/) — the same decision when it has to live
  in rows rather than in Go, for a role somebody creates at runtime.
- [Authentication](/docs/security/authentication) — establishing who is asking.
- [Middleware](/docs/http/middleware) — where `Owns` and `Gated` sit in the chain.
