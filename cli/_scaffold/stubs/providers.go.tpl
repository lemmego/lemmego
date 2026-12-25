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
	{{- if eq (printf "%s" .SessionDriver) "database"}}
	// SESSION_DRIVER=database's store for this dialect, registered by
	// importing it. Each dialect's store is its own package, so the project
	// links only this one; without the import the session provider refuses
	// to boot and names the package.
	_ "{{.SQLDriver.SessionStorePackage}}"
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
	{{- if .HasQueue}}
	"github.com/lemmego/lemmego/internal/configs"
	"github.com/lemmego/lemmego/internal/models"
	{{- end}}
	"github.com/lemmego/lemmego/internal/repos"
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
	// never the literal — it is which service it borrows, what it refuses to
	// do without, and why it sits where it does in this list — and that reads
	// better beside the module's own example than in a list of twenty.
	"github.com/lemmego/lemmego/internal/plugins"
)

// LoadProviders lists the providers the application boots, in order.
//
// Order matters. Providers run one at a time, in this order, and a provider
// can only resolve services the ones before it registered. The database
// connector therefore comes first among the providers that own resources:
// it publishes the connection under db.Connection, which is how any package
// that needs to store something finds this application's pool instead of
// opening a second one of its own.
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
			// The instrumented driver, so observe sees every statement —
			// see internal/plugins/observe_driver.go. The dialect still
			// comes from DB_DRIVER, so the migrator and the ORM generate
			// the same SQL.
			Driver: plugins.ObservedDriver,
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
		// After the connector whose pool it borrows, and before anything
		// whose queries are worth seeing. Off unless OBSERVE_ENABLED says
		// otherwise, because what it records includes request headers, bound
		// parameters and SQL.
		plugins.Observe(),
		{{- end}}
		// After the connectors, and that ordering is load-bearing rather than
		// tidy: SESSION_DRIVER=database resolves the application's connection
		// through db.Resolve, which finds nothing if this runs first. The
		// provider refuses to boot in that case instead of falling back,
		// because the fallback is an application that looks healthy and signs
		// everybody out.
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
			Opts: &auth.Opts{
				// A credential carries an id, never a copy of the user. This
				// is the one place that turns that id back into a row, so
				// every request resolves the same concrete type no matter
				// which credential arrived — a session cookie, a bearer
				// token, or an OAuth2 access token. Handlers read it with
				// auth.UserAs[*models.User](c).
				//
				// It costs one indexed lookup per authenticated request, and
				// buys the thing a token cannot give you: the row as it is
				// now, not as it was when the token was minted. A user
				// deactivated a minute ago is refused on the next request
				// rather than at expiry.
				//
				// The loader takes app.Context because LoadProviders runs
				// before the container exists — there is no app.App to close
				// over here. c.App() resolves it per request.
				UserLoader: func(c app.Context, id string) (any, error) {
					{{- if .UseGPA}}
					return repos.User().FindByID(c, id)
					{{- else}}
					return repos.User(c.App()).FindByID(c, id)
					{{- end}}
				},
			},
		},
		{{- end}}
		{{- if .HasModule "i18n"}}{{if .InertiaProvider}}
		// The catalogue as a shared prop, and <html lang> as template data.
		// After the renderer, whose shared props it registers into.
		&i18ninertia.Provider{},
		{{- end}}{{- end}}
		{{- if or (.HasModule "authz") (.HasModule "rbac")}}
		// After auth, because a policy's first question is who is asking and
		// the answer is resolved by the provider above. One provider carries
		// both typed policies and database-backed permissions.
		plugins.Authz(),
		{{- end}}
		{{- if .HasModule "tenancy"}}
		// After the connector and after auth: the registry reads the tenants
		// table, and the binding comes from the signed-in user's membership.
		plugins.Tenancy(),
		{{- end}}
		{{- if .HasModule "oauth2"}}
		// After auth: the consent screen asks the signed-in user to approve a
		// client, and ResourceOwner reads them off the context the auth
		// provider populated.
		plugins.OAuth2(),
		{{- end}}
		{{- if .HasModule "seo"}}
		plugins.Seo(),
		{{- end}}
		{{- if .HasModule "media"}}
		plugins.Media(),
		{{- end}}
		{{- if .HasModule "search"}}
		// After the connector, whose pool the postgres engine searches. A
		// configured engine that cannot be reached fails the boot rather
		// than answering nothing, which is why this is not lenient.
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
		// Realtime, after auth: a private channel is authorised against the
		// signed-in user, so the auth service has to be registered before a
		// subscriber arrives.
		plugins.Broadcast(),
		{{- end}}
		{{- if .HasModule "notify"}}
		// Last of the three it wires together: the database channel borrows
		// this application's pool, and the mail and broadcast channels are
		// the providers above. A channel registered before the thing it
		// delivers through would deliver nothing and say nothing about it.
		&plugins.NotificationsProvider{},
		{{- end}}
		{{- if .UseMCP}}
		// The MCP server, last and only outside production.
		//
		// Last, because it reports on everything the providers above
		// register — the database connection, the session store, the health
		// checks — and a provider listed before them would resolve nothing.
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
