---
title: Appendix
type: docs
prev: docs/architecture/
next: docs/appendix/upgrading
weight: 171
sidebar:
  open: true
---

## Environment Variables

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
| `DB_CONNECTION` | `sqlite` | Database driver |
| `DB_HOST` | `127.0.0.1` | Database host |
| `DB_PORT` | (driver default) | Database port |
| `DB_DATABASE` | `storage/database.sqlite` | Database name/path |
| `DB_USERNAME` | `root` | Database user |
| `DB_PASSWORD` | — | Database password |

{{< /tab >}}
{{< tab name="Session" >}}

| Variable | Default | Description |
|----------|---------|-------------|
| `SESSION_DRIVER` | `file` | Session store (`memory`, `file`, `redis`, `database`) |
| `SESSION_LIFETIME` | `120` | Session lifetime in minutes |
| `SESSION_COOKIE` | `lemmego_session` | Session cookie name |
| `REDIS_HOST` | `127.0.0.1` | Redis host |

{{< /tab >}}
{{< tab name="Filesystem" >}}

| Variable | Default | Description |
|----------|---------|-------------|
| `FILESYSTEM_DISK` | `local` | Default storage disk |
| `AWS_ACCESS_KEY_ID` | — | S3 access key |
| `AWS_SECRET_ACCESS_KEY` | — | S3 secret key |
| `AWS_DEFAULT_REGION` | `us-east-1` | S3 region |
| `AWS_BUCKET` | — | S3 bucket |

{{< /tab >}}
{{< tab name="Mail" >}}

| Variable | Default | Description |
|----------|---------|-------------|
| `MAIL_MAILER` | `smtp` | Mail driver |
| `MAIL_HOST` | `smtp.mailtrap.io` | SMTP host |
| `MAIL_PORT` | `2525` | SMTP port |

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
