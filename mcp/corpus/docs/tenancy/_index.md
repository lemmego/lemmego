---
title: Multi-tenancy
type: docs
prev: docs/rbac/
next: docs/ratelimit/
weight: 113
sidebar:
  open: true
---

`lemmego/tenancy` answers two questions for every request: which tenant is this
about, and may this caller see it. Reach for it when one deployment serves
several customers whose rows must never meet — a workspace product, an agency
tool, anything sold per organisation.

A tenant here is a row in your own table. The module resolves which one a
request names, checks the caller belongs to it, and opens a database
transaction bound to it so your queries are scoped without every call site
remembering to say so.

## Install

```shell
go get lemmego.org/tenancy
```

| Package | Holds |
| --- | --- |
| `tenancy` | resolving a tenant and authorising a caller |
| `tenancy/provider` | the request-path wiring |
| `tenancy/hostname` | the domain layout: which host is which surface |
| `tenancy/sqlstore` | a `Registry` backed by a table |
| `tenancy/rls` | PostgreSQL row-level security |
| `tenancy/customdomain` | DNS checks and lifecycle helpers for customer-owned domains |
| `tenancy/customdomain/cloudflare` | Cloudflare for SaaS hostname registration |
| `tenancy/customdomain/traefik` | Traefik routes for customer-owned domains at your origin |

It needs the [ORM](/docs/orm/) and, for row-level security, PostgreSQL.

## A header selects. It does not authorise.

This is the part to read twice. A header is client-supplied, so on its own it
says nothing about whether the caller may see that tenant. Taking the tenant
from a header and scoping the query to it — with nothing else — lets any
authenticated member of one tenant read another by typing its id, and both the
ORM predicate and the row-level security policy will enforce that choice
perfectly. The isolation machinery does not protect you here.

So the two steps are separate:

```go
ident, err := tenancy.Identify(r, cfg)                 // which tenant is this about
binding, err := tenancy.Authorize(ctx, reg, ident, principal)  // may they see it
```

`Identify` reads the host, the header or the path. `Authorize` asks your
`Registry` whether the principal is a member, and a caller who names a tenant
they do not belong to gets `tenancy.ErrNoTenant` — the same error as a tenant
that does not exist. One error for both, so a sign-in page cannot be used to
enumerate which companies are customers.

Where a user lookup itself needs a tenant — the users table is scoped, so
finding the user requires knowing the tenant — use the two halves. `Select`
resolves the tenant from the request, and `Confirm` authorises once you have
the principal that lookup produced. Nothing is bound in between.

## Register it

```go
&provider.Provider{
    Config:    cfg,                 // the domain layout and header names
    Registry:  sqlstore.New(db, sqlstore.Config{}),
    DB:        ormDB,
    Principal: func(c app.Context) (tenancy.Principal, bool) {
        user, ok := auth.UserAs[*models.User](c)
        return user, ok
    },
    SkipPrefixes: []string{"/assets", "/health"},
}
```

`Principal` is supplied by the application, because this module must not learn
what a session is. `SkipPrefixes` are paths that never need a tenant — built
assets, health checks — and skipping them avoids a transaction per request for
something that reads no rows.

### The session cookie must be host-only

Leave `SESSION_DOMAIN` empty. A session cookie scoped to a parent domain is
sent to every tenant subdomain, so one tenant's session would travel to
another's. The provider checks this in the configure phase: a
`SESSION_DOMAIN` that is set stops the boot, listed under `[tenancy]` with
every other configuration problem, before any connection is opened.

List the session provider before this one so the check sees its
configuration.

### Registering it from a provider of your own

The registry and the ORM handle usually come from the container, so you will
often build this provider inside one of your own and call its `Provide`. Give
your wrapper an `Unwrap` method returning it, so the configure phase still
runs the tenancy provider's checks:

```go
type tenantProvider struct{ inner *provider.Provider }

func (p *tenantProvider) Unwrap() app.Provider { return p.inner }

func (p *tenantProvider) Provide(pc *app.ProviderContext) error {
    p.inner.DB = ormconnector.Get(pc.App)
    p.inner.Registry = sqlstore.New(p.inner.DB.SQLDB(), sqlstore.Config{})
    p.inner.Config = tenancy.Config{Hostnames: hostname.Config{
        AppDomain: app.Get[*configs.Settings](pc).AppDomain,
    }}
    return p.inner.Provide(pc)
}
```

Forwarding `LoadConfig` — `func (p *tenantProvider) LoadConfig(c
*app.ConfigContext) { p.inner.LoadConfig(c) }` — does the same. Without
either, the configure-phase check is skipped; `Provide` still refuses a
parent-domain cookie, but only after the providers before it have started.

### Subdomains you serve yourself

Your application's domain is split into **surfaces** — the faces a request
can arrive on. With an app domain of `example.com`:

| Host | Surface |
|---|---|
| `example.com` | `hostname.SurfaceMarketing` |
| `sys.example.com` | `hostname.SurfacePlatform` |
| `app.example.com` | `hostname.SurfaceConsole` |
| `acme.example.com` | `hostname.SurfaceTenant`, tenant `acme` |

Any other label is read as a tenant's slug. So if you also run a page of your
own on a subdomain — an affiliate programme at `affiliates.example.com`, a
status page — list its label in `Named`. Otherwise it is looked up as a tenant
called `affiliates` and answers 404:

```go
import (
    "lemmego.org/tenancy"
    "lemmego.org/tenancy/hostname"
)

cfg := tenancy.Config{
    Hostnames: hostname.Config{
        AppDomain: "example.com",
        Named:     []string{"affiliates", "status"},
    },
}
```

A named label resolves to `hostname.SurfaceNamed`, no tenant is looked up for
it, and nobody can register it as a tenant slug. In a handler, ask which named
subdomain the request arrived on with `provider.NamedSurface`:

```go
func Home(c app.Context) error {
    label, ok := provider.NamedSurface(c)
    if !ok || label != "affiliates" {
        return c.NotFound()
    }
    return c.Text([]byte("Welcome, affiliates"))
}
```

It returns `false` on every other surface. To keep a whole group of routes on
named subdomains, put `provider.AssertSurface(hostname.SurfaceNamed)` in front
of them; a request from any other surface gets a 404.

### Verified customer domains

For tenants on their own domains, add a resolver that returns only verified,
active domain records. It receives a canonical host without a port and
returns the tenant slug plus an optional application-defined kind:

```go
HostResolver: func(ctx context.Context, host string) (tenancy.HostResolution, bool, error) {
    var result tenancy.HostResolution
    err := sqlDB.QueryRowContext(ctx, `
        SELECT tenants.slug, domains.type
          FROM domains
          JOIN tenants ON tenants.id = domains.tenant_id
         WHERE domains.domain = ?
           AND domains.is_verified = TRUE
           AND domains.deleted_at IS NULL
         LIMIT 1`, host,
    ).Scan(&result.TenantSlug, &result.Kind)
    if errors.Is(err, sql.ErrNoRows) {
        return tenancy.HostResolution{}, false, nil
    }
    return result, err == nil, err
},
```

Adapt the placeholder to your driver. Return `found=false` when the host has
no matching domain and an error only when the lookup could not answer. A
lookup failure produces HTTP 503; an unregistered host remains a 404. The
configured application domain and its subdomains retain their platform,
console, reserved-label and tenant-subdomain behavior, so a custom record
cannot shadow those surfaces. `Identification.HostKind` carries the returned
kind into the application, for example to distinguish a product portal from a
help center. The tenant is still loaded through the normal registry, and
protected routes still require membership authorization.

A zero `Config.Hostnames.AppDomain` is refused rather than defaulted: resolving
every host to one surface because nobody configured a domain is not a sensible
default.

### Register a customer domain with Cloudflare

`tenancy/customdomain` keeps DNS and edge-provider operations separate from
your tenant records. Store the hostname, tenant, and verification state in
your own database; keep the edge ID so you can resume synchronization after a
retry. The Cloudflare adapter uses Custom Hostnames for SaaS:

```go
import (
    "lemmego.org/tenancy/customdomain"
    "lemmego.org/tenancy/customdomain/cloudflare"
)

// The token and zone are fields of your configs.Settings, read from
// CLOUDFLARE_API_TOKEN and CLOUDFLARE_ZONE_ID.
settings := configs.From(ctx)
edge, err := cloudflare.New(cloudflare.Config{
    APIToken: settings.CloudflareAPIToken,
    ZoneID:   settings.CloudflareZoneID,
})
if err != nil {
    return err
}

host, err := customdomain.Sync(ctx, edge, savedEdgeID, "portal.customer.example")
if err != nil {
    return err
}
cnameOK, err := customdomain.CNAMEPointsTo(ctx, nil, host.Name, fallbackOrigin)
if err != nil {
    return err
}
verified := customdomain.Ready(cnameOK, host)
```

`Sync` recovers if Cloudflare created a hostname but your request lost the
response. It also switches certificate validation to HTTP when Cloudflare
first requests a TXT ownership record, so the customer only needs to point a
CNAME at your fallback origin. Mark the hostname verified only when `Ready`
returns true; your `HostResolver` should then return that tenant only for
verified, active records. The API token needs SSL and Certificates edit
permission for the zone.

### Route customer domains through Traefik

An edge such as Cloudflare for SaaS terminates TLS, then forwards the
request to your server with the customer's hostname still on it. If your
server sits behind [Traefik](https://doc.traefik.io/traefik/), Traefik needs a
router for that hostname, or the request matches nothing and fails.

`tenancy/customdomain/traefik` writes those routers for you as files in the
directory Traefik's file provider watches — one file per hostname:

```go
import "lemmego.org/tenancy/customdomain/traefik"

routes, err := traefik.New(traefik.Config{
    Dir:        "/etc/traefik/dynamic",
    ServiceURL: "http://app:8080",
})
if err != nil {
    return err // Dir or ServiceURL is empty
}

// When a domain is verified:
if err := routes.Write("portal.customer.example"); err != nil {
    return err
}

// When it is removed:
if err := routes.Remove("portal.customer.example"); err != nil {
    return err
}
```

`Write` creates `custom-portal-customer-example.yml`, holding a router with
the rule ``Host(`portal.customer.example`)`` and a service that sends the
request to `ServiceURL`. The file is written under a temporary name and
renamed into place, so Traefik never reads half of one.

| Option | Default |
|---|---|
| `Dir` | required — the directory Traefik's file provider watches |
| `ServiceURL` | required — where the requests go |
| `EntryPoints` | `websecure` |
| `CertResolver` | empty, which writes `tls: {}` so the entry point's own certificate setup applies |

Your process needs write access to `Dir`; it is created if it doesn't exist.

#### Keeping the directory in step

A missed `Write` or `Remove` — a crash between saving the domain and writing
its file — leaves the directory out of step with your database. Call
`Reconcile` on a timer with the hostnames that are verified right now:

```go
written, removed, err := routes.Reconcile(verifiedHosts)
```

It writes a file for each hostname that lacks one and removes every other
`custom-*.yml` file, including any it cannot read a hostname from. Use
`Exists(host)` to check one hostname, and `List()` to see every hostname
routed along with the names of files it could not read.

Hostnames are lowercased, and anything that is not a valid hostname is
refused with an error rather than written, so nothing a customer types can
escape the directory or alter the rule. `Remove` of a hostname with no file
succeeds.

## Read the current tenant

```go
tenant, ok := provider.Current(ctx)
tx, ok := provider.Tx(ctx)
```

`Tx` is the transaction the tenant is bound to. Queries run on it are scoped;
queries run on the bare handle are not.

Inside `Scoped` it is also the request's ambient transaction, so you rarely
need `Tx` at all: an `orm.Model[T]()` query made with `c` runs in it, and a
tenant-scoped model is filtered — and stamped on insert — with the request's
tenant:

```go
notes, err := orm.Model[models.Note]().Latest().All(c)   // this tenant's notes only
```

When `Scoped` returns, `c` carries what it did before, so nothing that runs
afterwards reaches the finished transaction. See
[Connections and transactions](/docs/orm/connections).

## Suspended and archived tenants

`Status.Serves` decides which tenants answer requests: `active`,
`delinquent` — an unpaid customer still signs in, so it can reach the page
that takes its money — and `provisioning`. A `suspended` or `archived` tenant
does not, and the provider refuses it **when it resolves the request**, from
its subdomain, a verified customer domain or a header, with the same 404 as
a tenant that never existed. Not later, in `Scoped`: a tenant named by its
host reaches every route that is not behind `Scoped` — the sign-in page, a
public board, a sitemap — on the strength of the resolution alone.

`tenancy.Select`, `Confirm` and `Authorize` return `tenancy.ErrUnavailable`
for one. To reach such a tenant on purpose, opt in:

- **On its own host**, `AdmitUnavailable` on the provider is asked about each
  request for a tenant that does not serve, and `true` lets that request
  through. `provider.Selected` carries the tenant, and `Scoped` still checks
  that the caller is a member:

  ```go
  &provider.Provider{
      // …
      AdmitUnavailable: func(r *http.Request, t tenancy.Tenant) bool {
          return t.Status == tenancy.StatusSuspended && strings.HasPrefix(r.URL.Path, "/billing")
      },
  }
  ```

  Admit only routes behind authentication and `Scoped`: an admitted route
  that is not is open to anybody who knows the host.
- **Anywhere else** — an operator console, a job that deletes an archived
  tenant, a billing webhook for a suspended one — no request arrives on the
  tenant's host, so nothing resolves it for you. Use
  `tenancy.SelectAnyStatus` to look it up and `tenancy.ConfirmAnyStatus` to
  authorise it; the second checks everything `Confirm` does except the
  status.

## Supply the registry

`Registry` is two methods, so you can back it with anything:

```go
type Registry interface {
    Lookup(ctx context.Context, id Identifier) (Tenant, error)
    IsMember(ctx context.Context, tenantID string, principal Principal) (bool, error)
}
```

`sqlstore.New` implements it over a table — `tenants` by default — and takes a
`MemberFunc` for the membership query, since only the application knows where
memberships live.

## Row-level security

On PostgreSQL, the ORM's predicate is not the only line of defence. `rls`
generates the policies and sets a transaction-local setting the policies read:

```go
cfg := rls.Config{Setting: "app.tenant_id", Column: "tenant_id"}
```

Run two checks at boot, in every environment:

```go
if err := rls.AssertNotPrivileged(ctx, db); err != nil {  // package function
    return err
}
if err := cfg.SelfTest(ctx, db); err != nil {              // method on Config
    return err
}
```

`AssertNotPrivileged` matters because **a superuser bypasses row-level security
entirely, and `FORCE` does not change that** — `FORCE` only subjects the
table's owner. A development PostgreSQL role is usually a superuser, so without
this check the policies are inert locally and an isolation test passes while
proving nothing.

`SelfTest` confirms the setting really is transaction-local. A connection
pooler in *statement* mode makes it session-level, which leaks the tenant
across requests; the check turns that into a startup error and returns
`rls.ErrNotIsolated`.

## Behaviour and limits

- **`Lookup` runs per request.** There is no cache. One belongs in front of
  your `Registry`, **keyed per source** — conflating a host-resolved and a
  header-resolved entry means one can poison the other, which is a tenant leak
  rather than a cache miss. `Binding.Source` is there to key them apart.
- **Raw SQL and many-to-many pivot reads are not scoped.** There is nowhere to
  inject a predicate into hand-written SQL, and a pivot is a bare table with no
  model and so no declared tenant column. Both are row-level security's job,
  which is why it is not optional on PostgreSQL.
- **A tenant is bound by the transaction**, which the provider holds for the
  request. Avoid outbound HTTP inside it: on a server that expires idle
  transactions the stream closes and the next query fails with no useful
  message.
- **A request naming two different tenants** — a host and a header that
  disagree — is `tenancy.ErrAmbiguous`, not a silent preference for one.
- **The realistic failure is a table that gains a tenant column and no
  policy.** Tests pass, the page works, and a customer finds it. Run the
  conformance check rather than relying on review.

## Next steps

- [Roles and permissions](/docs/rbac/) — scoped per tenant by default, with the
  tenant read off the same transaction.
- [The ORM](/docs/orm/) — the predicate that scopes a query, and the
  transaction the tenant binds to.
- [Authentication](/docs/security/authentication/) — the principal whose
  membership authorises the binding.
