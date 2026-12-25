# Every variable in this file is read once, before anything starts: by a
# framework module, or by internal/configs for this application's own
# settings. One that is missing or cannot be read stops the boot with the
# whole list, and `go run ./cmd/app config:check` prints that list without
# starting anything. An empty value is the same as an absent one, so a line
# left as FOO= keeps FOO's default; a commented line shows the default.

# The application: its name, where it is served, and which environment it is.
APP_NAME=Lemmego
APP_URL=http://localhost:1490
APP_ENV=development
APP_DEBUG=true
APP_HOST=
APP_PORT=1490

# Filled in by `make appkey`, which signs sessions and cookies. Empty is not a
# working value: an application left like this cannot authenticate anybody.
# The line exists empty rather than absent so that appkey has something to
# replace: it used to match any line mentioning APP_KEY and would overwrite the
# comment explaining it.
APP_KEY=
{{- if .EnableAuth}}

# Authentication. The JWT secret falls back to APP_KEY, which is usually what
# you want; set it to sign tokens with a key of their own.
#JWT_SECRET=
# How long a token lasts, as a duration.
#JWT_EXPIRATION=24h
# Where a request that must sign in is sent, and where signing in lands.
#AUTH_LOGIN_ROUTE=
#AUTH_HOME_ROUTE=/home
{{- if eq .Preset "mvc"}}
# Authenticate by JWT alone, with no session cookie: for an API with no
# cookie jar to renew. A bearer token cannot be revoked before it expires.
#AUTH_DISABLE_SESSION=false
{{- end}}
{{- end}}

# The bcrypt cost passwords are hashed at: 10 when unset, clamped to 4..31.
# Each step doubles the time a hash takes, for you and for whoever steals the
# database. Commented out on purpose: a test binary that imports apptest
# hashes at 4 when this is absent, and a value here would reach the tests
# whenever there is no .env.test. Production can raise it; 4 is for tests.
#BCRYPT_ROUNDS=10
{{- if .HasDatabase}}

# DB_CONNECTION names the connection and DB_DRIVER its driver. The application
# can tell the driver from a conventional name, but `lemmego run migrate` reads
# DB_DRIVER alone, so keep both.
DB_CONNECTION={{.SQLDriver.ConnectionName}}
DB_DRIVER={{.SQLDriver.DriverName}}
{{- if eq .SQLDriver "sqlite"}}
DB_DATABASE=./storage/database.sqlite
{{- else if eq .SQLDriver "libsql"}}
# A libSQL server is addressed by URL, so there is no DB_HOST or DB_PORT.
# Something has to be serving it: unlike sqlite, which the application creates
# as a file, libSQL is a server and the application is only a client. Nothing
# starts it for you except `make dev`, which starts one on this address when
# the host is loopback and nothing is listening yet.
#
# To run it yourself:
#
#     make libsql
#     # or: sqld --db-path $PWD/storage/data/libsql --http-listen-addr 127.0.0.1:8080
#
# The data directory is the server's, not the application's -- the application
# never sees a path. Use an absolute one: --db-path is relative to sqld's
# working directory, so a relative path silently creates a second, empty
# database when sqld is started from somewhere else, and every table then looks
# as though it was never migrated.
#
# Point DB_URL at a hosted libSQL instead and `make dev` starts nothing, which
# is the intended behaviour rather than an oversight.
DB_URL=http://127.0.0.1:8080

# And DATABASE_URL, because the two paths disagree about what a DSN is.
# `lemmego run migrate` builds its own from DB_HOST and friends, and
# migration.DataSource cannot express a URL at all -- it emits a sqlite file
# path, a MySQL user:pass@tcp(...) or Postgres keywords, and deliberately
# refuses libsql so it cannot quietly open a local FILE instead of the server.
# The migrator reads DATABASE_URL before it tries to build anything, so that
# is how it finds a libSQL server. Keep this in step with DB_URL above.
DATABASE_URL=http://127.0.0.1:8080
{{- else}}
DB_HOST=localhost
DB_PORT={{.SQLDriver.DefaultPort}}
DB_DATABASE=lemmego
DB_USERNAME=
DB_PASSWORD=
{{- if eq .SQLDriver "postgres"}}
# A local Postgres rarely serves TLS, so this says not to ask for it. Raise it
# to require or verify-full wherever the database is not local.
DB_SSLMODE=disable
{{- end}}

# Driver parameters as a query string, read by the application and by
# `lemmego run migrate` alike: "connect_timeout=5&application_name=app".
DB_PARAMS={{if eq .SQLDriver "postgres"}}sslmode=disable{{end}}
{{- end}}

# The connection pool. These are the defaults for {{.SQLDriver.DriverName}}; a
# zero means no limit.
{{- if or (eq .SQLDriver "mysql") (eq .SQLDriver "postgres")}}
#DB_MAX_OPEN_CONNS=100
#DB_MAX_IDLE_CONNS=10
#DB_CONN_MAX_LIFETIME=2h
{{- else}}
#DB_MAX_OPEN_CONNS=0
#DB_MAX_IDLE_CONNS=0
#DB_CONN_MAX_LIFETIME=0
{{- end}}
#DB_CONN_MAX_IDLE_TIME=0

{{- if eq .SQLDriver "postgres"}}

# pgx prepares and keeps every statement with arguments on each connection, so
# DB_STATEMENT_CACHE and DB_STATEMENT_CACHE_SIZE do not apply here and setting
# either fails the boot. Behind a connection pooler that cannot keep prepared
# statements (PgBouncer in transaction mode before 1.21, or with
# max_prepared_statements=0) add default_query_exec_mode=exec to DB_PARAMS.
{{- else}}

# The Lemmego ORM runs a query with arguments on a statement it prepares once
# per connection and keeps, up to DB_STATEMENT_CACHE_SIZE of them. Turn it off
# behind a connection pooler that cannot keep prepared statements.
#DB_STATEMENT_CACHE=true
#DB_STATEMENT_CACHE_SIZE=64
{{- end}}
{{- end}}

# Logging. Every one of these has a working default, so the whole block can be
# deleted.
#
# LOG_CHANNEL: console (readable lines, split across stdout and stderr), file
# (JSON in a rotating file), json (JSON on stderr, for a platform that collects
# stdio), stack (console and file together) or null. Defaults to console in
# development and stack in production.
LOG_CHANNEL=console
LOG_LEVEL=debug
# LOG_SPLIT_STREAMS: warn and above to stderr, everything below to stdout.
#
# On by default for a server and off for a CLI command, which is almost always
# right: a container platform classifies a line by the stream it arrived on, so
# a server writing info to stderr has every routine line recorded as an error,
# while a command's stdout is the output somebody ran it for.
#
# Set it to true for a worker or a scheduler — a long-running server that
# happens to be spelled as a subcommand, where the default answers the wrong
# question. The same case LOG_QUIET exists for.
# LOG_SPLIT_STREAMS=true
LOG_FILE=storage/logs/app.log
# Rotate on size as well as date, so a loop cannot fill the disk overnight.
LOG_DAILY=true
LOG_MAX_SIZE=33554432
LOG_MAX_FILES=7

# Storage: the disk a file goes to when none is named.
FILESYSTEM_DISK={{.FilesystemDisk}}

# Where uploads live. Absolute in a real deployment: a relative path resolves
# against the working directory, so a single binary started from anywhere else
# writes its uploads somewhere else and serves nothing, with a 404 as the only
# symptom. The fs provider logs the root it resolved at boot.
#
# Two disks are rooted under it: app/public is served in full at /storage/,
# app/private is not served and is the default.
STORAGE_PATH=./storage
{{- if eq .FilesystemDisk "s3"}}
AWS_ACCESS_KEY_ID=
AWS_SECRET_ACCESS_KEY=
AWS_DEFAULT_REGION=us-east-1
AWS_BUCKET=
# For an S3-compatible service other than AWS, such as R2 or MinIO.
AWS_ENDPOINT=
# The bucket's public or CDN address, if it has one: disk.URL builds on it.
# Without it a file's link is a presigned disk.TemporaryURL.
AWS_URL=
{{- end}}

# Uploads: what c.Store refuses when a call sets no rules of its own
# (app.MaxSize and app.FileTypes on a call replace these; app.AnyType lifts
# the type rule). A size in bytes or with a unit: 512KB, 10MB.
UPLOAD_MAX_SIZE=10MB
# Media types sniffed from the file's bytes, never the browser's claim:
# exact (image/png) or a family (image/*). SVG is left out on purpose: it can
# carry script, which runs as this application when served from its origin.
UPLOAD_ALLOWED_TYPES=image/jpeg,image/png,image/gif,image/webp,application/pdf

# Sessions: memory, file, redis or database.
SESSION_DRIVER={{.SessionDriver}}
# Minutes, or a duration with a unit such as 2h.
SESSION_LIFETIME=120
# The cookie is <SESSION_COOKIE>_session, Secure in production unless
# SESSION_SECURE_COOKIE says otherwise, and SameSite lax.
#SESSION_COOKIE=lemmego
#SESSION_SECURE_COOKIE=
#SESSION_SAME_SITE=lax
#SESSION_DOMAIN=
{{- if eq .SessionDriver "file"}}
#SESSION_FILES=./storage/session
{{- end}}
{{- if .HasCache}}

# The cache: memory, file or redis, and how long an entry lives by default,
# in seconds.
CACHE_DRIVER={{.CacheDriver}}
CACHE_TTL=3600
#CACHE_PREFIX=lemmego_cache:
{{- if eq .CacheDriver "file"}}
#CACHE_FILE_PATH=storage/framework/cache
{{- end}}
{{- if eq .CacheDriver "redis"}}
# The cache's own Redis database on the shared connection below; set
# CACHE_REDIS_ADDR to put it on another server.
#CACHE_REDIS_DB=1
{{- end}}
{{- end}}
{{- if .HasQueue}}

# The queue: sql keeps jobs in this application's database, redis in Redis.
TASKER_DRIVER={{.QueueDriver}}
# Workers per queue: a count for the default queue, or queue=count pairs.
#TASKER_WORKERS=3
#TASKER_MAX_ATTEMPTS=3
# Where the queue dashboard is mounted.
#TASKER_ROUTE_PREFIX=/tasker
{{- if .EnableAuth}}
# Who may open the queue dashboard: a comma-separated list of email
# addresses, read by internal/configs. Empty means nobody, which is the safe
# default — the dashboard can retry, cancel and delete jobs.
TASKER_ADMINS=
{{- end}}
{{- end}}
{{- if .UsesRedis}}

# One connection, shared by everything that uses Redis. REDIS_URL, when set,
# names all of it at once: redis://:password@host:6379/0.
REDIS_HOST=localhost
REDIS_PORT=6379
REDIS_PASSWORD=
#REDIS_URL=
{{- end}}
{{- if .InertiaProvider}}

# Server-side rendering is on unless INERTIA_SSR says otherwise. Set it to
# false to work on a page without a renderer in the way. A render that fails
# is an error outside production and falls back to the client in it, so check
# a production page's body for data-server-rendered="true" rather than
# trusting a 200.
#
# The standalone renderer's port on this machine; the default is 13714.
# bootstrap/ssr/ssr.js listens on it, `lemmego dev` starts the renderer on it
# when that bundle exists, and the application renders against
# 127.0.0.1 on it unless INERTIA_SSR_URL names another address. Projects can
# use different ports to run side by side. The renderer reads this when it
# starts, so changing only the port does not require rebuilding the bundle.
INERTIA_SSR_PORT=13714

# Set false to skip server-side rendering in the application. The dev command
# will also skip starting the standalone renderer.
INERTIA_SSR=
# Where the application finds the renderer, when it is not on
# INERTIA_SSR_PORT on this machine. Set, it wins over INERTIA_SSR_PORT.
#INERTIA_SSR_URL=

# Inertia DevTools recording, for the browser extension's panel. Empty means
# on in development and off in production; true or false forces it. Outside
# development the entries are only served to whoever the app authorizes.
INERTIA_DEVTOOLS_ENABLED=
{{- end}}
{{- if .HasModule "mail"}}

# Mail. With no MAIL_MAILER and no MAIL_HOST the log transport stays in
# place, which writes the envelope and — outside production — the rendered
# body, so a verification link is readable during development without a relay.
# MAIL_MAILER is log, smtp, mailgun, postmark, resend or brevo; empty means
# smtp when MAIL_HOST is set. The HTTP APIs are for a host that blocks
# outbound SMTP.
MAIL_MAILER=
MAIL_HOST=
MAIL_PORT=587
MAIL_USERNAME=
MAIL_PASSWORD=
# tls, starttls or none.
MAIL_ENCRYPTION=
MAIL_EHLO_DOMAIN=
# How long a send may take, in seconds.
MAIL_TIMEOUT=10
MAIL_FROM_ADDRESS=hello@example.com
MAIL_FROM_NAME={{.Name}}
# Where the mail templates live.
#MAIL_TEMPLATES=resources/mail
# Write rendered bodies to the log: on by default outside production, off in
# it, where the links in a body are working credentials.
#MAIL_LOG_BODIES=
MAILGUN_DOMAIN=
MAILGUN_SECRET=
MAILGUN_ENDPOINT=
POSTMARK_TOKEN=
POSTMARK_MESSAGE_STREAM=
RESEND_KEY=
BREVO_API_KEY=
{{- end}}
{{- if .HasModule "media"}}

# The disk renditions are written to. public is served at /storage/, which is
# what an <img> needs; put originals somewhere unserved if you keep them.
MEDIA_DISK=public
# The largest image accepted, in pixels and in bytes, and the JPEG quality
# renditions are written at.
#MEDIA_MAX_PIXELS=40000000
#MEDIA_MAX_BYTES=20971520
#MEDIA_QUALITY=82
{{- end}}
{{- if .HasModule "search"}}

# postgres searches the tsvector columns this application already has and
# needs nothing else running. meilisearch keeps its own index and must be
# reachable at boot, as does typesense.
SEARCH_ENGINE=postgres
SEARCH_PREFIX={{.Name}}_
SEARCH_MEILISEARCH_URL=http://127.0.0.1:7700
SEARCH_MEILISEARCH_KEY=
#SEARCH_TYPESENSE_URL=http://127.0.0.1:8108
#SEARCH_TYPESENSE_SEARCH_KEY=
#SEARCH_TYPESENSE_WRITE_KEY=
{{- end}}
{{- if .HasModule "pay"}}

# Stripe. Livemode is derived from the secret key's own prefix, so there is no
# flag here that could disagree with the key in use.
#
# Two webhook secrets, so one can be rotated without an interval in which
# events are refused — and a refused event is money moving with nothing
# recording it. `stripe listen --forward-to localhost:1490/pay/webhook`
# prints one for development.
STRIPE_SECRET_KEY=
STRIPE_WEBHOOK_SECRET=
STRIPE_WEBHOOK_SECRET_PREVIOUS=
{{- end}}
{{- if .HasModule "broadcast"}}

# memory for one process, redis for more than one. An unreachable Redis fails
# the boot rather than falling back, because a fallback passes staging — where
# there is one replica and every subscriber is local — and then delivers half
# the events in production.
BROADCAST_BUS=memory
# The origins a page may open a connection from, comma separated. A
# WebSocket is not subject to CORS, so this is the only thing standing between
# any page on the internet and a connection with the viewer's cookies. Empty
# means APP_URL alone.
BROADCAST_ALLOWED_ORIGINS=
# How often an idle stream is written to, under your proxy's idle timeout
# (nginx and the usual load balancers allow 60s).
#BROADCAST_HEARTBEAT=15s
# With BROADCAST_BUS=redis: the shared connection below, its own database, and
# a prefix, required because pub/sub ignores the database and two applications
# on one Redis would deliver each other's events.
#BROADCAST_REDIS_ADDR=
#BROADCAST_REDIS_DB=2
#BROADCAST_REDIS_PREFIX={{.Name}}
{{- end}}
{{- if .HasModule "tenancy"}}

# Multi-tenancy. Every host under this domain resolves to a tenant label, so
# company.example.test reaches the tenant whose slug is "company". There is no
# default: resolving every host to one surface because nobody configured a
# domain is not something this can guess.
#
# A tenant can also be named with the X-Tenant-Slug header. Naming one is not
# the same as being allowed to see it — membership is what authorises, and it
# is a row in tenant_users.
TENANCY_APP_DOMAIN=example.test
{{- end}}
{{- if .HasModule "oauth2"}}

# The OAuth2 authorization server. This application issues the tokens; it is
# not a client for signing in elsewhere.
#
# The issuer is the iss claim of every token and the issuer in the discovery
# document, so it must be this application's public URL. It falls back to
# APP_URL, which is usually what you want.
OAUTH_ISSUER=
# Where the endpoints are mounted. The discovery document and the JWKS stay at
# the root whatever this says, as RFC 8414 requires.
OAUTH_ROUTE_PREFIX=/oauth
# The RSA keypair tokens are signed with. Generate it with
# `lemmego run oauth:keys`; storage/ is already gitignored.
OAUTH_KEYS_PATH=./storage/oauth
# Token lifetimes, as durations.
#OAUTH_ACCESS_TOKEN_TTL=1h
#OAUTH_REFRESH_TOKEN_TTL=336h
# PKCE and refresh-token rotation are on unless these say otherwise, and
# turning either off is a decision to write down rather than a default.
#OAUTH_REQUIRE_PKCE=true
#OAUTH_REFRESH_ROTATION=true
# Dynamic client registration (RFC 7591), off unless this says otherwise.
#OAUTH_REGISTRATION_ENABLED=false
{{- end}}
{{- if .HasModule "observe"}}

# Off unless this says otherwise, because an entry holds request headers,
# bound parameters and SQL.
OBSERVE_ENABLED=false
# Where the dashboard is mounted, and the token it asks for in
# X-Observe-Token, read by internal/configs. An empty token means nobody gets
# in, which is deliberate: it serves every statement this application has run.
OBSERVE_ROUTE_PREFIX=/observe
OBSERVE_TOKEN=
# The fraction of requests recorded, 0 to 1. Leave it at 1 in development.
OBSERVE_SAMPLE=1
# Paths left out, comma separated; a trailing * matches everything under one.
# The dashboard's own requests are left out already.
OBSERVE_IGNORE_PATHS=/readyz,/build/*
# JSON and form request bodies, with secrets withheld, and what a failed
# request answered: true, false, or failed for a failed request's only.
# Empty means true in development and failed in production.
OBSERVE_RECORD_BODIES=
# The largest request or response body kept, in bytes, and how long an entry
# is kept, in hours.
OBSERVE_MAX_BODY_BYTES=65536
OBSERVE_RETENTION=168
{{- end}}
{{- if .HasModule "i18n"}}

# Where the catalogue lives. The provider searches upward from the working
# directory, so `go test ./internal/...` finds it too.
I18N_PATH=resources/lang
# The locales served, the first being the default.
#I18N_LOCALES=en
# The cookie a visitor's choice is remembered in, and the header a CDN names
# the visitor's country in.
#I18N_COOKIE=locale
#I18N_COUNTRY_HEADER=CF-IPCountry
# A query parameter that picks the locale, ?lang=fr with "lang". Off unless
# this names one.
#I18N_QUERY_KEY=
{{- end}}
