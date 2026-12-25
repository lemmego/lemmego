package bootstrap

import (
	{{- if and .HasQueue .EnableAuth}}
	"slices"

	{{- end}}
	"lemmego.org/app"
	"lemmego.org/logger"
	"lemmego.org/providers/fs"
	"lemmego.org/providers/session"
{{- if .HasDatabase}}
	// The database/sql driver, for its side effect. Registering one is the
	// application's choice: migration, queue and ormconnector used to import
	// sqlite, MySQL and Postgres together, so every project linked all three
	// and paid for the two it had never configured.
	{{- if eq (printf "%s" .SQLDriver) "sqlite"}}
	_ "github.com/glebarez/go-sqlite"
	{{- else if eq (printf "%s" .SQLDriver) "mysql"}}
	_ "github.com/go-sql-driver/mysql"
	{{- else if eq (printf "%s" .SQLDriver) "postgres"}}
	_ "github.com/jackc/pgx/v5/stdlib"
	{{- else if eq (printf "%s" .SQLDriver) "libsql"}}
	_ "github.com/tursodatabase/libsql-client-go/libsql"
	{{- end}}
{{- end}}
	{{- if eq .FilesystemDisk "s3"}}
	// The S3 driver. fsys serves local from its root and every cloud driver
	// from a subpackage, so a deployment links only the storage it uses; the
	// s3 disk itself is read from AWS_* in fs.Provider's Configure hook below.
	"lemmego.org/fsys/s3"
	{{- end}}
	{{- if .EnableAuth}}
	"lemmego.org/auth"
	{{- if .UseORMConnector}}
	"lemmego.org/auth/ormauth"
	{{- end}}
	{{- if .HasQueue}}
	"github.com/lemmego/lemmego/internal/configs"
	{{- end}}
	{{- if or .HasQueue .UseORMConnector}}
	"github.com/lemmego/lemmego/internal/models"
	{{- end}}
	{{- if not .UseORMConnector}}
	"github.com/lemmego/lemmego/internal/repos"
	{{- end}}
	{{- end}}
	{{- if .HasCache}}
	"lemmego.org/cache"
	// Only the store this project uses is registered, so a project that does
	// not cache in Redis does not link a Redis client. Import
	// lemmego.org/cache/drivers instead to register all four.
	_ "lemmego.org/cache/store/{{.CacheDriver}}"
	{{- end}}
	{{- if .HasQueue}}
	"lemmego.org/tasker/queue"

	"github.com/lemmego/lemmego/internal/schedule"
	{{- end}}
	{{- if .HasModule "mail"}}
	"lemmego.org/mail"
	_ "lemmego.org/mail/transports"
	{{- end}}
	{{- if .HasModule "oauth2"}}
	_ "lemmego.org/oauth2"
	{{- end}}
	{{- if .HasModule "notify"}}
	notifyprovider "lemmego.org/notify/provider"
	{{- end}}
	{{- if .UseMCP}}
	lemmegomcp "lemmego.org/mcp"
	{{- end}}
	{{- if .InertiaProvider}}
	"lemmego.org/inertia"
	{{- end}}
	{{- if .UseORMConnector}}
	ormconnector "lemmego.org/connectors/orm"
	{{- end}}
	{{- if .UseGormConnector}}
	gormconnector "lemmego.org/connectors/gorm"
	{{- end}}
	{{- if .UseBunConnector}}
	bunconnector "lemmego.org/connectors/bun"
	{{- end}}
	{{- if .HasModule "i18n"}}{{if .InertiaProvider}}
	"lemmego.org/i18n/i18ninertia"
	{{- end}}{{- end}}
	// Each optional module is constructed in internal/plugins, one file per
	// module, rather than inline here. The interesting part of wiring one is
	// never the literal — it is which service it borrows and what it refuses
	// to do without — and that reads better beside the module's own example
	// than in a list of twenty.
	"github.com/lemmego/lemmego/internal/plugins"
)

// LoadProviders lists the providers the application boots.
//
// Providers start one at a time, and each declares the services it needs
// from the others — the session store and the queue need the database
// connection, say — so each starts after what it needs wherever it is
// listed. Among providers that need nothing of each other, this order is
// kept. A need nothing provides stops the boot and names the provider that
// would; LEMMEGO_BOOT_TRACE=1 prints the order they started in and how long
// each took.
func LoadProviders() []app.Provider {
	providers := []app.Provider{
		// First, and for a reason worth keeping: every provider after this
		// one logs while it boots, and a record emitted before this runs goes
		// to slog's bare default instead of the file, format and level this
		// application configured. Set LOG_CHANNEL and the rest in .env, or
		// fix something in code with &logger.Provider{Configure: ...}.
		&logger.Provider{},
		// The public disk is served in full at /storage/, and the default
		// disk is not served at all — see fs.DefaultConfig for the layout
		// under STORAGE_PATH and why the split rather than an allowlist.
		//
		// Uploads reach it with c.Store("avatar", "public", "avatars"), and
		// its files' URLs are APP_URL/storage/<path>. The default disk is for
		// anything that should not be readable by anybody with the URL; link
		// to one of its files with disk.TemporaryURL. No disk is built until
		// it is first used.
		&fs.Provider{
			PublicDisk: "public", PublicEntireDisk: true,
			{{- if eq .FilesystemDisk "s3"}}
			// The s3 disk, from AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY,
			// AWS_DEFAULT_REGION, AWS_BUCKET, AWS_ENDPOINT and AWS_URL (a
			// public or CDN base; without it, link with TemporaryURL).
			Configure: func(cfg *fs.Config, c *app.ConfigContext) {
				cfg.Disks["s3"] = s3.DiskFromEnv(c.Env(), "AWS")
			},
			{{- end}}
		},
		{{- if .UseORMConnector}}
		&ormconnector.Provider{
			{{- if .UseGPA}}
			UseGPA: true,
			{{- end}}
			{{- if .HasModule "observe"}}
			// Opens the connection through observe's driver wrapper, so
			// observe records every statement run on it — the ORM's, raw
			// SQL, the queue's and the session store's.
			Observe: true,
			{{- end}}
		},
		{{- end}}
		{{- if .UseGormConnector}}
		&gormconnector.Provider{{if .UseGPA}}{UseGPA: true}{{else}}{}{{end}},
		{{- end}}
		{{- if .UseBunConnector}}
		&bunconnector.Provider{{if .UseGPA}}{UseGPA: true}{{else}}{}{{end}},
		{{- end}}
		{{- if .HasModule "observe"}}
		// Off unless OBSERVE_ENABLED says otherwise, because what it records
		// includes request headers, bound parameters and SQL.
		plugins.Observe(),
		{{- end}}
		// SESSION_DRIVER=database stores sessions on the database
		// connection. With no connector it refuses to boot rather than fall
		// back, because the fallback is an application that looks healthy
		// and signs everybody out.
		&session.Provider{},
		{{- if .HasCache}}
		&cache.Provider{},
		{{- end}}
		{{- if .HasQueue}}
		&queue.Provider{
			// The recurring tasks, declared in internal/schedule. Run them
			// with `lemmego run schedule:work`, as one process.
			Tasks: schedule.Register,
			{{- if .EnableAuth}}
			// The queue dashboard can retry, cancel and delete jobs, so it
			// stays shut until this says otherwise. Add yourself to
			// TASKER_ADMINS to get in — see configs.Settings.
			DashboardAuth: func(c app.Context) bool {
				// Check first. The dashboard is mounted as a raw handler, so
				// none of the route middleware ran for this request and
				// nothing has looked at the cookie yet; without this the
				// user is always absent and the answer is always no.
				if err := auth.Check(c); err != nil {
					return false
				}
				user, ok := auth.UserAs[*models.User](c)
				return ok && slices.Contains(configs.From(c).TaskerAdmins, user.Email)
			},
			{{- else}}
			// This project has no authentication, so there is nobody to
			// recognise and the dashboard stays closed. Set DashboardAuth to
			// a predicate of your own — a shared secret header, say — to
			// open it.
			{{- end}}
		},
		{{- end}}
		{{- if .HasModule "i18n"}}
		// Before the renderer, because the catalogue reaches the browser as a
		// shared Inertia prop and the locale has to be resolvable by the time
		// a page is built.
		plugins.I18n(),
		{{- end}}
		{{- if .InertiaProvider}}
		// Server-side rendering is on unless INERTIA_SSR=false — see
		// .env.example.
		&inertia.Provider{},
		{{- end}}
		{{- if .EnableAuth}}
		&auth.Provider{
			// The JWT secret is JWT_SECRET, falling back to APP_KEY, and
			// the rest of auth.Config — JWT_EXPIRATION, AUTH_LOGIN_ROUTE,
			// AUTH_HOME_ROUTE — is read from .env too.
			{{- if ne .Preset "mvc"}}
			Configure: func(cfg *auth.Config, _ *app.ConfigContext) {
				// An API has no cookie jar to renew, so there is no session
				// to keep. Note that a bearer token cannot be revoked before
				// it expires.
				cfg.DisableSession = true
			},
			{{- end}}
			// How auth reaches the users table: by the id a credential
			// carries — a session, a bearer token, an OAuth2 access token —
			// and by the email a person signs in with. Every request resolves
			// the same concrete type whichever credential arrived, and
			// handlers read it with auth.UserAs[*models.User](c).
			//
			// It costs one indexed lookup per authenticated request, and buys
			// what a token cannot: the row as it is now. A user deactivated a
			// minute ago is refused on the next request, not at expiry.
			{{- if .UseORMConnector}}
			//
			// ormauth reads the key type from the model and signs in by the
			// email column against password; ormauth.Login("username") and
			// ormauth.Password("password_hash") name other columns. The model
			// implements nothing.
			Users: ormauth.Users[models.User](),
			{{- else}}
			//
			// internal/repos/auth_users.go is yours: written once by
			// `lemmego gen auth-adapter`, it is the two lookups over {{if eq (printf "%s" .ORM) "gorm"}}GORM{{else}}Bun{{end}}.
			Users: repos.AuthUsers{},
			{{- end}}
		},
		{{- end}}
		{{- if .HasModule "i18n"}}{{if .InertiaProvider}}
		// The catalogue as a shared prop, and <html lang> as template data.
		// It needs the renderer, whose shared props it registers into.
		&i18ninertia.Provider{},
		{{- end}}{{- end}}
		{{- if or (.HasModule "authz") (.HasModule "rbac")}}
		// One provider carries both typed policies and database-backed
		// permissions; a policy's first question, who is asking, is answered
		// by auth.
		plugins.Authz(),
		{{- end}}
		{{- if .HasModule "tenancy"}}
		// The registry reads the tenants table, and the binding comes from
		// the signed-in user's membership.
		plugins.Tenancy(),
		{{- end}}
		{{- if .HasModule "oauth2"}}
		// The consent screen asks the signed-in user to approve a client, and
		// clients and tokens are kept on the database connection.
		plugins.OAuth2(),
		{{- end}}
		{{- if .HasModule "seo"}}
		plugins.Seo(),
		{{- end}}
		{{- if .HasModule "media"}}
		plugins.Media(),
		{{- end}}
		{{- if .HasModule "search"}}
		// The postgres engine searches the database connection. A configured
		// engine that cannot be reached fails the boot rather than answering
		// nothing.
		plugins.Search(),
		{{- end}}
		{{- if .HasModule "pay"}}
		plugins.Pay(),
		{{- end}}
		{{- if .HasModule "mail"}}
		// The mailer. What it sends through, and from whom, is read from
		// MAIL_* — see .env.example. The blank import of
		// lemmego.org/mail/transports registers every built-in transport, so
		// MAIL_MAILER can name smtp, mailgun, postmark, resend or brevo;
		// import only the one you send through to link nothing else.
		//
		// With no MAIL_MAILER and no MAIL_HOST the log transport stays in
		// place, and that is the right default rather than a placeholder:
		// outside production it writes the rendered body as well as the
		// envelope, so a verification link is readable in the log during
		// development without a relay to send it through.
		//
		// An unknown MAIL_MAILER, or a transport missing its credentials,
		// stops the boot. Falling back to the log would be quieter and
		// worse: a typo in production would write every password reset to a
		// log and send none of them.
		&mail.Provider{},
		{{- end}}
		{{- if .HasModule "broadcast"}}
		// Realtime: a private channel is authorised against the signed-in
		// user.
		plugins.Broadcast(),
		{{- end}}
		{{- if .HasModule "notify"}}
		// Notifications. With no Channels it builds them from what is
		// registered: the database channel and its inbox on the database
		// connection, mail when the mail provider is present (queued when
		// the queue is), broadcast when broadcasting is. It starts after
		// those wherever it is listed. Channels: […] replaces the defaults.
		&notifyprovider.Provider{},
		{{- end}}
		{{- if .UseMCP}}
		// The MCP server, only outside production. It reports on what the
		// providers above register — the database connection, the session
		// store, the health checks.
		//
		// Not in production, because it serves this application's
		// configuration and database to whatever starts it. It is
		// stdio-only, so it is not reachable over the network and this is
		// not a hole being closed; it is a development tool, and a
		// production binary should not carry a command that reads the
		// database. app.When decides once APP_ENV is read; pass the provider
		// alone if you want it everywhere.
		app.When(func(c *app.ConfigContext) bool { return !c.App().InProduction() }, &lemmegomcp.Provider{}),
		{{- end}}
	}

	// Linked plugin providers run after the framework and application
	// providers above, so they can resolve the services those providers own.
	providers = append(providers, plugins.LinkedProviders()...)

	return providers
}
