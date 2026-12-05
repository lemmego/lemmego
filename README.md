# Lemmego

[![Coveralls](https://coveralls.io/repos/github/lemmego/lemmego/badge.svg?branch=main)](https://coveralls.io/github/lemmego/lemmego?branch=main)
[![Codecov](https://codecov.io/gh/lemmego/lemmego/branch/main/graph/badge.svg)](https://codecov.io/gh/lemmego/lemmego)

Lemmego is a full-stack Go framework. Its Go packages live in one module,
`lemmego.org`, so applications can import the parts they use without managing
a separate module version for every package.

```sh
go get lemmego.org/app
```

The command resolves the `lemmego.org` module. Package paths remain focused:
for example, applications import `lemmego.org/auth`,
`lemmego.org/orm`, or `lemmego.org/tasker/queue`.

## Packages

| Area | Import paths |
| --- | --- |
| Core and tooling | `lemmego.org/app`, `lemmego.org/config`, `lemmego.org/db`, `lemmego.org/req`, `lemmego.org/res`, `lemmego.org/middleware`, `lemmego.org/session`, `lemmego.org/providers/...`, `lemmego.org/apptest`, `lemmego.org/cli` |
| Identity and access | `lemmego.org/auth`, `lemmego.org/authz`, `lemmego.org/oauth2`, `lemmego.org/rbac`, `lemmego.org/tenancy`, `lemmego.org/modules` |
| Persistence | `lemmego.org/orm`, `lemmego.org/migration`, `lemmego.org/gpa`, `lemmego.org/gpa/adapters/{bun,gorm,mongo,orm,redis}`, `lemmego.org/connectors/{bun,gorm,orm}` |
| Application services | `lemmego.org/broadcast`, `lemmego.org/cache`, `lemmego.org/fsys`, `lemmego.org/i18n`, `lemmego.org/mail`, `lemmego.org/media`, `lemmego.org/notify`, `lemmego.org/pay`, `lemmego.org/ratelimit`, `lemmego.org/search`, `lemmego.org/seo`, `lemmego.org/tasker`, `lemmego.org/tasker/queue` |
| Frontend and operations | `lemmego.org/inertia`, `lemmego.org/templ`, `lemmego.org/log`, `lemmego.org/observe`, `lemmego.org/mcp` |

Adapter and connector families are grouped under their parent package. Other
capabilities keep short, top-level import paths.

## Install the CLI

```sh
go install lemmego.org/cli/cmd@latest
```

Then scaffold an application with `lemmego new`. See the
[CLI guide](cli/README.md) and the [Lemmego documentation](https://lemmego.github.io).

## Versioning

The Go packages share one version, tagged from this repository. Applications
still compile only the imported package dependency graph; the module's other
packages do not get linked into the resulting binary merely because they share
the module.

