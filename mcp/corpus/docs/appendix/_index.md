---
title: Appendix
type: docs
prev: docs/architecture/
next: docs/appendix/upgrading
weight: 181
sidebar:
  open: true
---

## Environment Variables

The variables most projects set. Each module's page lists the rest, and your
project's `.env.example` lists every variable it reads. An empty value is the
same as an unset one. Run `go run ./cmd/app config:check` to see what your
environment resolves to problems.

{{< tabs >}}
{{< tab name="Application" >}}

| Variable | Default | Description |
|----------|---------|-------------|
| `APP_NAME` | `Lemmego` | Application name |
| `APP_ENV` | `development` | Environment (`production`, `development`) |
| `APP_DEBUG` | `false` | Enable debug mode |
| `APP_PORT` | `1490` | HTTP server port |
| `APP_HOST` | *(all interfaces)* | HTTP server bind host |
| `APP_URL` | `http://localhost:1490` | Application URL |
| `APP_KEY` | — | 32-byte base64 encryption key |

{{< /tab >}}
{{< tab name="Database" >}}

| Variable | Default | Description |
|----------|---------|-------------|
| `DB_CONNECTION` | `sqlite` | The connection's name (`sqlite`, `libsql`, `mysql`, `pgsql`) |
| `DB_DRIVER` | follows `DB_CONNECTION` | `sqlite`, `libsql`, `mysql` or `postgres` |
| `DB_URL` | — | A connection URL; a libSQL server's address |
| `DB_HOST` | `localhost` | Database host |
| `DB_PORT` | `5432` / `3306` | Database port |
| `DB_DATABASE` | `./storage/database.sqlite`, else `lemmego` | Database name/path |
| `DB_USERNAME` | `root` on MySQL | Database user |
| `DB_PASSWORD` | — | Database password |
| `DB_MAX_OPEN_CONNS`, `DB_MAX_IDLE_CONNS` | `100`, `10` on Postgres | Connection pool size |
| `DB_CONN_MAX_LIFETIME`, `DB_CONN_MAX_IDLE_TIME` | `2h` on Postgres | Connection recycling, as a duration |

{{< /tab >}}
{{< tab name="Session" >}}

| Variable | Default | Description |
|----------|---------|-------------|
| `SESSION_DRIVER` | `file` | Session store (`memory`, `file`, `redis`, `database`) |
| `SESSION_LIFETIME` | `120m` | Session lifetime, as a duration or bare minutes |
| `SESSION_COOKIE` | `lemmego_session` | Session cookie name |
| `REDIS_URL` | — | The shared Redis connection, as a URL |
| `REDIS_HOST` | `localhost` | Shared Redis host |
| `REDIS_PORT` | `6379` | Shared Redis port |

{{< /tab >}}
{{< tab name="Filesystem" >}}

| Variable | Default | Description |
|----------|---------|-------------|
| `FILESYSTEM_DISK` | `local` | Default storage disk |
| `STORAGE_PATH` | `./storage` | Where the local disks live |
| `AWS_ACCESS_KEY_ID` | — | S3 access key |
| `AWS_SECRET_ACCESS_KEY` | — | S3 secret key |
| `AWS_DEFAULT_REGION` | `us-east-1` | S3 region |
| `AWS_BUCKET` | — | S3 bucket |

{{< /tab >}}
{{< tab name="Mail" >}}

| Variable | Default | Description |
|----------|---------|-------------|
| `MAIL_MAILER` | `log`, or `smtp` when `MAIL_HOST` is set | Mail transport |
| `MAIL_HOST` | — | SMTP host |
| `MAIL_PORT` | `587` | SMTP port |
| `MAIL_FROM_ADDRESS` | — | Sender address |
| `MAIL_FROM_NAME` | `APP_NAME` | Sender name |

{{< /tab >}}
{{< /tabs >}}

## Package Summary

All packages below are published together from the `lemmego.org` Go module.
They keep separate import paths so applications can depend on the APIs they
use.

| Area | Import paths |
| --- | --- |
| Core | `lemmego.org/...`, `lemmego.org/apptest`, `lemmego.org/cli` |
| Identity | `lemmego.org/auth`, `lemmego.org/authz`, `lemmego.org/oauth2`, `lemmego.org/rbac`, `lemmego.org/tenancy`, `lemmego.org/modules` |
| Persistence | `lemmego.org/orm`, `lemmego.org/migration`, `lemmego.org/gpa`, `lemmego.org/gpa/adapters/{bun,gorm,mongo,orm,redis}`, `lemmego.org/connectors/{bun,gorm,orm}` |
| Application | `lemmego.org/ai`, `lemmego.org/broadcast`, `lemmego.org/cache`, `lemmego.org/fsys`, `lemmego.org/i18n`, `lemmego.org/mail`, `lemmego.org/media`, `lemmego.org/notify`, `lemmego.org/pay`, `lemmego.org/ratelimit`, `lemmego.org/search`, `lemmego.org/seo` |
| Jobs | `lemmego.org/tasker`, `lemmego.org/tasker/queue` |
| Frontend and operations | `lemmego.org/inertia`, `lemmego.org/templ`, `lemmego.org/log`, `lemmego.org/observe`, `lemmego.org/mcp` |

The module has one version tag. Go's package dependency analysis keeps unused
framework code out of a built application; sharing a module does not by itself
link every package into the binary.

## Next steps

- [Upgrade notes](/docs/appendix/upgrading) — every change that needs action on
  your project.
- [FAQ](/docs/appendix/faq) — the questions that come up most.
- [Configuration](/docs/configuration) — reading these values in your own code.
