> Looking for signing users in? See Authentication (`auth`), the lemmego-auth skill.

## When to use this skill

When deciding whether *this* user may do *this* to *this record*. Roles and
permissions that are not about a specific record are `rbac`; who the user is at
all is `auth`.

## An ability is a value

    // internal/policies/policies.go
    var PostUpdate = authz.Define("post.update",
        func(c app.Context, user *models.User, post *models.Post) authz.Decision {
            if post.UserID == user.ID {
                return authz.Allow()
            }
            return authz.Deny("you can only edit your own posts")
        })

    var AdminAccess = authz.DefineGate("admin.access",
        func(c app.Context, user *models.User) authz.Decision { … })

Define it **once, at package level**. It needs no registration: `Define`
records it for every registry, and defining the name twice — or `Register`ing
it as well — panics at startup. Inside a function that runs twice it panics the
second time, so never define one in a handler or a test body.

## Two calls, and they are not interchangeable

    // In a handler: Authorize, because the reason matters.
    if err := policies.PostUpdate.Authorize(c, post); err != nil {
        return err // 403 with the rule's reason; 401 for nobody
    }

    // In a view: Can, because you are deciding whether to render a button.
    canEdit := policies.PostUpdate.Can(c, post)

Handing an ability anything but its resource type does not compile. A
`GateAbility` has `Allowed(c)` and `Authorize(c)` instead, for an ability with
no record attached. `Explain` returns the `Decision` with its reason.

`Authorize` returns an error carrying the policy's own reason, and returning it
gives the reader the sentence the policy wrote rather than a bare 403 they
cannot act on. `Can` throws that away for a boolean.

Load the record first and ask once. A handler that asks about two records to
decide one thing is usually missing a policy.

**The name still works where a string is wanted**: `authz.Gated(policies.AdminAccess.Name())`
as route middleware, `authz.Owns(policies.PostUpdate.Name(), load)`, and the
string functions `authz.Authorize(c, "post.update", post)`, `Can`,
`AuthorizeGate`, `Allowed` — which is what an `rbac` permission code goes
through. Prefer the value in new code; the strings are not deprecated.

## An ability nobody registered is denied

`authz` refuses an unregistered ability before any `Before` hook runs. That is
deliberate and has a consequence worth knowing: **a typo in an ability name is
a denial, not a silent pass** — including for somebody who is supposed to be
allowed everything. If a permission check is failing for an administrator, look
for the missing registration before looking at the role. A defined ability's
value cannot be mistyped, which is one reason to prefer it.

## Before hooks and string rules are registered at boot

    &authz.Provider{Policies: policies.Register}

    func Register(r *authz.Registry) {
        authz.Before(r, func(c app.Context, user *models.User) (authz.Decision, bool) { … })
        authz.Register(r, "post.publish", rule) // a string ability, if you have one
    }

`Before` hooks and observers apply to defined abilities too. The provider goes
in `LoadProviders`, with authentication — a policy compares a record's owner
against the signed-in user, and without one every policy would be asked about
nobody and would have to answer no, which is a working module that refuses
everything. Without the provider a typed check answers like a string one: `Can`
is false and `Authorize` is a 500.

## The two hook shapes

- A **`Gate`** answers one named ability. One gate per ability code.
- **`Before`** is handed the subject and **not** the ability, so it cannot
  implement per-ability checks — but it is the only hook that runs for a
  resource policy, defined or registered with `Register`.

That asymmetry is why `rbac` installs both; see the `lemmego-rbac` skill before
wiring roles into this.

## Check first

`module-api` on `authz` for signatures, `search-docs` section `authz` for the
walkthrough. In a generated project, `internal/routes/authz.go` and
`internal/policies/` hold a worked example — read those before inventing a
second shape beside them.
