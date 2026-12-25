package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"lemmego.org/app"
	"lemmego.org/db"
	"lemmego.org/tasker"
	"lemmego.org/tasker/cmd"
	"lemmego.org/tasker/driver/redisdriver"
	"lemmego.org/tasker/driver/sqldriver"
	"lemmego.org/tasker/scheduler"
	"lemmego.org/tasker/supervisor"
	"lemmego.org/tasker/web"
)

type Provider struct {
	// Configure changes the queue configuration after it is read from
	// TASKER_* and before it is validated:
	//
	//	&queue.Provider{Configure: func(cfg *queue.Config, c *app.ConfigContext) {
	//	    cfg.Workers = map[string]int{"default": 3, "mail": 2}
	//	}}
	//
	// The result is published as *queue.Config.
	Configure func(cfg *Config, c *app.ConfigContext)

	// DashboardAuth decides whether a request may use the management
	// dashboard. Return true to let it through, false to answer 401.
	//
	// The dashboard can retry, cancel and delete jobs, so it stays closed
	// until this is set: leaving it nil is not "no authentication", it is
	// "no access". That is deliberate — the failure mode of the opposite
	// default is a public button that clears somebody's queue.
	//
	// It takes an app.Context rather than a user, because "may this person
	// use it" is a question about the request, and the answer usually needs
	// the application's own user type:
	//
	//	DashboardAuth: func(c app.Context) bool {
	//	    if err := auth.Check(c); err != nil {
	//	        return false
	//	    }
	//	    user, ok := auth.UserAs[*models.User](c)
	//	    return ok && slices.Contains(admins, user.Email)
	//	},
	//
	// Call auth.Check yourself, and call it first. The dashboard is mounted
	// as a raw http.Handler, so none of the router's middleware runs for it
	// and nothing has looked at the request's cookie by the time this is
	// called. Omit it and the user is always absent, so the answer is always
	// no — an honest failure, but a puzzling one.
	//
	// Check resolves a session cookie and a bearer token alike, so one rule
	// covers both. Nothing stops a check that ignores users entirely — a
	// shared secret header, an IP allowlist — which is why this is a
	// predicate over the request and not over a user interface.
	DashboardAuth func(c app.Context) bool

	// Tasks declares the application's recurring tasks — queued jobs,
	// console commands and closures — on a fluent schedule. The scaffold
	// keeps it in internal/schedule:
	//
	//	Tasks: schedule.Register,
	//
	//	func Register(s *scheduler.Schedule) {
	//	    s.Job[*jobs.PruneDrafts]().DailyAt("03:00")
	//	    s.Command("posts:prune", "--days=30").Hourly().WithoutOverlapping()
	//	    s.Call("refresh-sitemap", refreshSitemap).EveryFifteenMinutes()
	//	}
	//
	// Declaring them is all this does. Nothing is started, because a
	// scheduler started wherever it was constructed would run in every web
	// process and every worker, and an hourly job would fire once per
	// instance. Start it with `lemmego run schedule:work`, as one process.
	//
	// A malformed cron expression, an unknown time zone or two tasks with
	// one name fails startup rather than producing a task that never runs.
	Tasks func(s *scheduler.Schedule)

	// Schedule returns jobs to run on cron expressions, the v0.7 form. It
	// keeps working beside Tasks — each entry is added with Schedule.Add,
	// read in time.Local as before — and Tasks' s.Add takes the same
	// values.
	//
	// Deprecated: declare the tasks with Tasks; it will be removed in v0.9.0.
	Schedule func(a app.App) []scheduler.ScheduledJob

	mu           sync.RWMutex
	resolved     *Config
	manager      *tasker.Manager
	supervisor   *supervisor.Supervisor
	scheduler    *scheduler.Scheduler
	driver       tasker.Driver
	shutdownOnce sync.Once
	shutdownErr  error
}

// LoadConfig resolves the application's *queue.Config in the configure
// phase.
func (p *Provider) LoadConfig(c *app.ConfigContext) {
	app.ResolveConfig(c, "queue", ConfigFromEnv, p.Configure)
}

func (p *Provider) Provide(a *app.ProviderContext) error {
	resolved, err := app.RequireConfig[Config](a, "queue")
	if err != nil {
		return err
	}
	// The application's connections resolve as *db.Config, which is what the
	// connector opened — and what apptest points at a scratch database — so
	// a DSN derived from it names the application's database.
	dbCfg, _ := app.Lookup[*db.Config](a)
	effective := resolved.effective(dbCfg)
	cfg := &effective

	// Borrow the application's connection when there is one and no DSN was
	// configured to point somewhere else. Before this, the queue re-derived
	// a DSN from the same sql block the ORM reads, with its own precedence
	// rules — and the two drifted: the ORM ignored a connection's url key
	// while the queue preferred it, so a scaffolded project ran its queue
	// against an in-memory database and lost every job on restart.
	//
	// Nothing is registered when the project has no database, and that is
	// fine: the derive path below still handles a queue with its own DSN.
	conn, _ := db.Resolve(a)

	d, err := createDriver(cfg, conn)
	if err != nil {
		return fmt.Errorf("tasker: failed to create driver: %w", err)
	}
	logDriverSource(cfg, conn)

	if sd, ok := d.(interface{ Migrate(context.Context) error }); ok {
		if err := sd.Migrate(context.Background()); err != nil {
			_ = d.Close()
			return fmt.Errorf("tasker: failed to migrate: %w", err)
		}
	}

	// Every job runs on a context carrying this application, so a job reads
	// its own application's configuration with app.ConfigFrom(ctx) or
	// app.GetFrom(ctx) and reaches its services through app.FromContext.
	application := a.App
	mgr := tasker.NewConfiguredManager(tasker.Config{
		Driver:             d,
		DefaultQueue:       tasker.QueueName(cfg.DefaultQueue),
		DefaultMaxAttempts: cfg.DefaultMaxAttempts,
		// The workers renew a running job's lease every third of
		// TASKER_REQUEUE_SEC, and the supervisor reaps a job only once it
		// has gone that long without a renewal.
		LeaseTimeout: cfg.RequeueTimeout,
		LegacyKinds:  cfg.LegacyKinds,
		BaseContext: func(ctx context.Context) context.Context {
			return app.ContextWithApp(ctx, application)
		},
	})
	p.mu.Lock()
	p.resolved = cfg
	p.manager = mgr
	p.driver = d
	p.mu.Unlock()

	if err := a.Register(mgr); err != nil {
		return err
	}
	// Queued event listeners (event.ListenQueued) dispatch their jobs onto
	// this manager.
	a.Events().UseQueue(func(ctx context.Context, job tasker.Job) error {
		_, err := mgr.Dispatch(ctx, job)
		return err
	})
	// The process-wide fallback for a Dispatch whose context carries no
	// application; one that shares its process (apptest) only fills an
	// empty slot. See app.WithSharedProcess.
	if !app.SharesProcess(a) {
		tasker.SetGlobal(mgr)
	} else {
		tasker.SwapGlobal(nil, mgr)
	}

	if !a.RunningInConsole() {
		supCfg := supervisorConfig(cfg)
		sup := supervisor.New(mgr, supCfg)
		if err := a.Register(sup); err != nil {
			return err
		}

		srv := newWebServer(mgr, sup, cfg.RoutePrefix)
		if p.DashboardAuth != nil {
			srv.UseAuth(p.dashboardGuard(a))
			// The dashboard posts from a browser, so state-changing
			// requests need a token as well as a session.
			srv.UseCSRF()
		} else {
			slog.Warn("queue: the tasker dashboard is mounted but closed; " +
				"set queue.Provider.DashboardAuth to open it")
		}
		if err := a.Register(srv); err != nil {
			return err
		}
		p.mu.Lock()
		p.supervisor = sup
		p.mu.Unlock()
	}

	// Built in every process, console included: a command that inspects or runs
	// the schedule needs it registered, and building it dispatches nothing.
	sched, err := p.buildScheduler(a)
	if err != nil {
		return fmt.Errorf("queue: %w", err)
	}
	if sched != nil {
		if err := a.Register(sched); err != nil {
			return err
		}
	}

	return nil
}

func (p *Provider) AddCommands() []app.Command {
	return []app.Command{
		func(a app.App) *cobra.Command {
			mgr, _ := a.Services().Lookup[*tasker.Manager]()
			return cmd.WorkCommand(mgr, p.workOptions()...)
		},
		ScheduleCommand,
		ScheduleListCommand,
		ScheduleRunCommand,
		RunScheduledCommand,
	}
}

// workOptions runs tasker:work on the application's TASKER_* timings —
// above all TASKER_REQUEUE_SEC, how long a running job's lease lasts —
// rather than the supervisor's defaults, which is what it ran on before.
func (p *Provider) workOptions() []cmd.WorkOption {
	p.mu.RLock()
	resolved := p.resolved
	p.mu.RUnlock()
	if resolved == nil {
		return nil
	}
	return []cmd.WorkOption{cmd.WithSupervisorConfig(supervisorConfig(resolved))}
}

func (p *Provider) AddRoutes() app.RouteCallback {
	return func(a app.App) {
		srv, ok := a.Services().Lookup[*web.Server]()
		if !ok || srv == nil {
			return
		}
		p.mu.RLock()
		cfg := p.resolved
		p.mu.RUnlock()
		if cfg == nil {
			return
		}
		a.Router().Handle(routePattern(cfg.RoutePrefix), srv)
	}
}

func (p *Provider) Shutdown(ctx context.Context) error {
	p.shutdownOnce.Do(func() {
		p.mu.RLock()
		sup := p.supervisor
		mgr := p.manager
		driver := p.driver
		p.mu.RUnlock()

		var shutdownErrors []error
		if sup != nil {
			if err := sup.Stop(ctx); err != nil {
				shutdownErrors = append(shutdownErrors, fmt.Errorf("stop supervisor: %w", err))
			}
		}
		if mgr != nil {
			if err := mgr.Stop(ctx); err != nil {
				shutdownErrors = append(shutdownErrors, fmt.Errorf("stop manager: %w", err))
			}
			tasker.SwapGlobal(mgr, nil)
		}
		if driver != nil {
			if err := driver.Close(); err != nil {
				shutdownErrors = append(shutdownErrors, fmt.Errorf("close driver: %w", err))
			}
		}
		p.shutdownErr = errors.Join(shutdownErrors...)
	})
	return p.shutdownErr
}

func routePattern(prefix string) string {
	return prefix + "/"
}

func newWebServer(mgr *tasker.Manager, sup *supervisor.Supervisor, prefix string) *web.Server {
	return web.NewWithPrefix(mgr, sup, prefix)
}

// dashboardGuard adapts DashboardAuth to the middleware tasker expects.
//
// The dashboard is a plain http.Handler mounted on the router, so there is no
// app.Context in scope and no way to ask auth anything. app.NewContext builds
// one around the raw request, which is what lets a project write its rule in
// terms of its own user type.
//
// The rebound request is what goes downstream: Set writes onto the request's
// context, so anything the predicate resolved — the loaded user, most of all
// — would be dropped if the original were passed on instead.
func (p *Provider) dashboardGuard(a app.App) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := app.NewContext(a, w, r)
			if !p.DashboardAuth(c) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			next.ServeHTTP(w, c.Request())
		})
	}
}

// supervisorConfig is the supervisor's configuration for cfg's workers and
// timings.
func supervisorConfig(cfg *Config) supervisor.Config {
	supCfg := supervisor.DefaultConfig()
	supCfg.Queues = make(map[tasker.QueueName]supervisor.QueueConfig)
	for name, count := range cfg.Workers {
		supCfg.Queues[tasker.QueueName(name)] = supervisor.QueueConfig{
			MaxWorkers: count,
			MinWorkers: 1,
		}
	}
	supCfg.EnableAutoscale = cfg.EnableAutoscale
	if cfg.HeartbeatInterval > 0 {
		supCfg.HeartbeatInterval = cfg.HeartbeatInterval
	}
	if cfg.RequeueTimeout > 0 {
		supCfg.RequeueTimeout = cfg.RequeueTimeout
	}
	if cfg.RequeueInterval > 0 {
		supCfg.RequeueInterval = cfg.RequeueInterval
	}
	if cfg.PruneAfter > 0 {
		supCfg.PruneAfter = cfg.PruneAfter
	}
	if cfg.PruneInterval > 0 {
		supCfg.PruneInterval = cfg.PruneInterval
	}
	return supCfg
}

func createDriver(cfg *Config, conn db.Connection) (tasker.Driver, error) {
	switch cfg.Driver {
	case "sql", "postgres", "mysql", "sqlite", "sqlite3":
		borrow, err := shouldBorrow(cfg, conn)
		if err != nil {
			return nil, err
		}
		if !borrow && cfg.DSN == "" {
			if cfg.dsnErr != nil {
				return nil, cfg.dsnErr
			}
			return nil, fmt.Errorf("tasker: no DSN for the %s queue; set TASKER_DSN", cfg.DriverName)
		}
		settings := sqldriver.Config{
			DSN:             cfg.DSN,
			DriverName:      cfg.DriverName,
			MaxOpenConns:    cfg.MaxOpenConns,
			MaxIdleConns:    cfg.MaxIdleConns,
			ConnMaxLifetime: cfg.ConnMaxLifetime,
			TablePrefix:     cfg.TablePrefix,
		}
		if borrow {
			settings.DB = conn.SQLDB()
			settings.Dialect = string(conn.Dialect())
		}
		return sqldriver.NewDriver(settings)
	case "redis":
		return redisdriver.NewDriver(redisdriver.Config{
			Addr:      cfg.Redis.Addr,
			Password:  cfg.Redis.Password,
			DB:        cfg.Redis.DB,
			PoolSize:  cfg.Redis.PoolSize,
			KeyPrefix: cfg.Redis.Prefix,
		})
	default:
		return nil, fmt.Errorf("unsupported tasker driver: %s", cfg.Driver)
	}
}

// shouldBorrow reports whether the queue should run against the application's
// connection rather than opening its own.
//
// An explicitly configured DSN always wins: that is how an application says
// "keep the queue in its own database", which is a legitimate choice for
// isolating job traffic from request traffic.
//
// A dialect disagreement is refused rather than resolved. If the queue is
// configured for postgres and the application opened mysql, one of the two is
// wrong, and guessing would generate SQL the database rejects at the first
// job rather than at boot.
func shouldBorrow(cfg *Config, conn db.Connection) (bool, error) {
	if conn == nil || cfg.dsnExplicit {
		return false, nil
	}
	if conn.SQLDB() == nil || conn.Dialect() == db.DialectUnknown {
		return false, nil
	}

	requested := cfg.DriverName
	if cfg.Driver != "" && cfg.Driver != "sql" {
		requested = cfg.Driver
	}
	if requested == "" {
		return true, nil
	}
	wanted, known := db.ParseDialect(requested)
	if !known {
		return false, fmt.Errorf("tasker: unsupported driver %q", requested)
	}
	if wanted != conn.Dialect() {
		return false, fmt.Errorf(
			"tasker: configured for %s but the application's database is %s; "+
				"set TASKER_DSN to give the queue its own database, or unset TASKER_DRIVER and TASKER_SQL_DRIVER to share the application's",
			wanted, conn.Dialect())
	}
	return true, nil
}

// logDriverSource says which database the queue ended up on. Sharing the
// application's connection is silent and invisible otherwise, and the failure
// this replaces — a queue quietly running somewhere else — was invisible
// precisely because nothing ever said.
func logDriverSource(cfg *Config, conn db.Connection) {
	if cfg.Driver == "redis" {
		slog.Info("tasker: using redis", "addr", cfg.Redis.Addr)
		return
	}
	if borrow, err := shouldBorrow(cfg, conn); err == nil && borrow {
		slog.Info("tasker: sharing the application's database connection",
			"connection", conn.Name(), "dialect", conn.Dialect())
		return
	}
	slog.Info("tasker: opening its own database connection",
		"driver", cfg.DriverName, "dsn", redactDSN(cfg.DSN))
}

// redactDSN keeps credentials out of the log while leaving enough to tell one
// database from another, which is the whole point of logging it.
func redactDSN(dsn string) string {
	if at := strings.LastIndex(dsn, "@"); at >= 0 {
		return "***@" + dsn[at+1:]
	}
	return dsn
}

// Needs orders the queue after the database connector, whose connection
// TASKER_DRIVER=database keeps jobs on. Optional, because the redis and
// memory drivers do without one.
func (p *Provider) Needs() []app.Key {
	return []app.Key{app.KeyOf[db.Connection]().Optional()}
}
