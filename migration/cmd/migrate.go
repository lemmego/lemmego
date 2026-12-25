package cmd

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"
	"lemmego.org/config"
	"lemmego.org/db/dbconfig"
	"lemmego.org/migration"
)

var migrateCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "create a new empty migrations file",
	Run: func(cmd *cobra.Command, args []string) {
		if len(args) < 1 {
			fmt.Println("Migration name is required")
			return
		}
		name := args[0]
		paths, err := cmd.Flags().GetStringSlice("path")
		if err != nil {
			fmt.Println("Unable to read flag `path`", err.Error())
			return
		}
		if len(paths) > 1 {
			fmt.Println("Only one --path may be supplied to create")
			return
		}
		if len(paths) == 1 {
			err = migration.CreateMigrationIn(paths[0], name)
		} else {
			err = migration.CreateMigration(name)
		}
		if err != nil {
			fmt.Println("Unable to create migration", err.Error())
			return
		}
	},
}

func selectMigrationPaths(cmd *cobra.Command, migrator *migration.Migrator) error {
	paths, err := cmd.Flags().GetStringSlice("path")
	if err != nil {
		return err
	}
	return migrator.UsePaths(paths...)
}

// applyTimeout bounds the run: --timeout for this run, else
// MIGRATION_TIMEOUT, else migration.DefaultTimeout. Zero means no limit, and
// a duration needs its unit ("90s", "15m"): a bare number is refused rather
// than read as nanoseconds or seconds.
func applyTimeout(cmd *cobra.Command, migrator *migration.Migrator) error {
	env := config.ProcessEnv()
	timeout := env.Duration("MIGRATION_TIMEOUT", migration.DefaultTimeout)
	if err := env.Err(); err != nil {
		return err
	}
	// A string rather than a duration flag, so "not given" is the empty
	// string and MIGRATION_TIMEOUT applies, rather than a default that hides
	// it.
	if raw, _ := cmd.Flags().GetString("timeout"); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil {
			return fmt.Errorf("--timeout %q is not a duration; use a unit, for example 15m, or 0 for none", raw)
		}
		timeout = parsed
	}
	if timeout < 0 {
		return errors.New("migration: the timeout cannot be negative; use 0 for none")
	}
	migrator.SetTimeout(timeout)
	return nil
}

func GetDriver(cmd *cobra.Command) (string, error) {
	driver, err := cmd.Flags().GetString("driver")
	if err != nil {
		return "", err
	}

	if driver == "" {
		driver = os.Getenv("DB_DRIVER")
	}

	if driver == "" {
		return "", fmt.Errorf("driver is required")
	}

	return driver, nil
}

func GetDSN(cmd *cobra.Command, driver string) (string, error) {
	dsnStr, err := cmd.Flags().GetString("dsn")
	if err != nil {
		return "", err
	}

	// DATABASE_URL_UNPOOLED first, because a migration must not run through a
	// transaction pooler.
	//
	// Neon and Supabase both publish two URLs for one database: a pooled one
	// fronted by PgBouncer in transaction mode, and a direct one. Their
	// documentation steers applications at the pooled URL, so that is what
	// lands in a deployment's environment as DATABASE_URL — and it is the
	// wrong endpoint for this command twice over.
	//
	// pgx prepares every parameterised query as a named statement over the
	// extended protocol and keeps it on the connection for next time. Under
	// transaction pooling the next query may reach a backend that never saw
	// the statement, which fails as "prepared statement ... does not exist"
	// — intermittently, depending on which backend answers. (lib/pq, which
	// lemmego used before, used the unnamed statement and failed as "bind
	// message supplies N parameters, but prepared statement \"\" requires M".)
	// The migrator's own bookkeeping queries are parameterised, so a schema
	// change can fail halfway through a deploy and report a message about a
	// statement nobody wrote.
	//
	// Pooled connections are also session-less by design, so anything a
	// migration does that outlives a statement — an advisory lock, a SET, a
	// session-scoped temp table — silently applies to whichever backend
	// answered rather than to the migration.
	//
	// An explicit --dsn still wins, because somebody naming an endpoint has
	// said which one they mean.
	if dsnStr == "" {
		dsnStr = os.Getenv("DATABASE_URL_UNPOOLED")
	}

	if dsnStr == "" {
		dsnStr = os.Getenv("DATABASE_URL")
	}

	// Otherwise the connection the application itself opens: DB_HOST, DB_PORT,
	// DB_DATABASE, DB_USERNAME, DB_PASSWORD, DB_PARAMS and DB_SSLMODE read by
	// the same code and turned into a DSN by the same builder as the
	// connectors use, so the two cannot name different databases. The driver
	// is the one this command was given.
	if dsnStr == "" {
		env := config.ProcessEnv().With(map[string]string{"DB_DRIVER": driver})
		conn := dbconfig.ConnectionFromEnv(env, "DB")
		if err := env.Err(); err != nil {
			return "", err
		}
		dsnStr, err = conn.DSN()
		if err != nil {
			return "", err
		}
	}

	return dsnStr, nil
}

var migrateUpCmd = &cobra.Command{
	Use:   "up",
	Short: "run up migrations",
	Run: func(cmd *cobra.Command, args []string) {
		step, err := cmd.Flags().GetInt("step")
		if err != nil {
			fmt.Println("Unable to read flag `step`", err.Error())
			return
		}

		driver, err := GetDriver(cmd)
		if err != nil {
			fmt.Println(err)
			return
		}

		dsnStr, err := GetDSN(cmd, driver)
		if err != nil {
			fmt.Println(err)
			return
		}

		db := migration.NewDB(dsnStr, driver)
		if db == nil {
			fmt.Println("Unable to connect to the database")
			return
		}

		migrator, err := migration.Init(db, driver)
		if err != nil {
			fmt.Println("Unable to fetch migrator", err.Error())
			return
		}
		if err := selectMigrationPaths(cmd, migrator); err != nil {
			fmt.Println("Unable to select migration paths", err)
			return
		}
		if err := applyTimeout(cmd, migrator); err != nil {
			fmt.Println("Unable to read the migration timeout", err)
			return
		}
		err = migrator.Up(step)
		if err != nil {
			fmt.Println("Unable to run `up` migrations", err.Error())
			return
		}
	},
}

var migrateDownCmd = &cobra.Command{
	Use:   "down",
	Short: "run down migrations",
	Run: func(cmd *cobra.Command, args []string) {
		step, err := cmd.Flags().GetInt("step")
		if err != nil {
			fmt.Println("Unable to read flag `step`", err.Error())
			return
		}

		driver, err := GetDriver(cmd)
		if err != nil {
			fmt.Println(err)
			return
		}

		dsnStr, err := GetDSN(cmd, driver)
		if err != nil {
			fmt.Println(err)
			return
		}

		db := migration.NewDB(dsnStr, driver)
		if db == nil {
			fmt.Println("Unable to connect to the database")
			return
		}

		migrator, err := migration.Init(db, driver)
		if err != nil {
			fmt.Println("Unable to fetch migrator", err.Error())
			return
		}
		if err := selectMigrationPaths(cmd, migrator); err != nil {
			fmt.Println("Unable to select migration paths", err)
			return
		}
		if err := applyTimeout(cmd, migrator); err != nil {
			fmt.Println("Unable to read the migration timeout", err)
			return
		}

		err = migrator.Down(step)
		if err != nil {
			fmt.Println("Unable to run `down` migrations", err.Error())
			return
		}
	},
}

var migrateFreshCmd = &cobra.Command{
	Use:   "fresh",
	Short: "drop all migrated schema and rerun every migration",
	Long:  "Destructively roll back every registered migration currently applied, then run the full migration set from the beginning.",
	RunE: func(cmd *cobra.Command, args []string) error {
		driver, err := GetDriver(cmd)
		if err != nil {
			return err
		}
		dsnStr, err := GetDSN(cmd, driver)
		if err != nil {
			return err
		}
		db := migration.NewDB(dsnStr, driver)
		if db == nil {
			return fmt.Errorf("unable to connect to the database")
		}
		defer db.Close()
		migrator, err := migration.Init(db, driver)
		if err != nil {
			return fmt.Errorf("unable to initialize migrator: %w", err)
		}
		if err := selectMigrationPaths(cmd, migrator); err != nil {
			return fmt.Errorf("unable to select migration paths: %w", err)
		}
		if err := applyTimeout(cmd, migrator); err != nil {
			return fmt.Errorf("unable to read the migration timeout: %w", err)
		}
		fmt.Println("Refreshing database: all applied migration data will be removed")
		return migrator.Fresh()
	},
}

var migrateStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "display status of each migrations",
	Run: func(cmd *cobra.Command, args []string) {
		driver, err := GetDriver(cmd)
		if err != nil {
			fmt.Println(err)
			return
		}

		dsnStr, err := GetDSN(cmd, driver)
		if err != nil {
			fmt.Println(err)
			return
		}

		db := migration.NewDB(dsnStr, driver)
		if db == nil {
			fmt.Println("Unable to connect to the database")
			return
		}
		migrator, err := migration.Init(db, driver)
		if err != nil {
			fmt.Println("Unable to fetch migrator", err.Error())
			return
		}
		if err := selectMigrationPaths(cmd, migrator); err != nil {
			fmt.Println("Unable to select migration paths", err)
			return
		}

		if err := migrator.MigrationStatus(); err != nil {
			fmt.Println("Unable to fetch migration status", err.Error())
			return
		}
	},
}

func init() {
	// Add "--name", "--driver" and "--dsn" flags to "create" command
	migrateCreateCmd.Flags().StringP("name", "n", "", "Name for the migration")
	migrateCreateCmd.Flags().StringP("driver", "d", "", "Driver Name")
	migrateCreateCmd.Flags().StringP("dsn", "u", "", "Data Source Name")
	migrateCreateCmd.Flags().StringSlice("path", nil, "Relative migration path for generation (for example: tenant)")

	// Add "--step", "--driver" and "--dsn" flags to "up" and "down" command
	migrateUpCmd.Flags().IntP("step", "s", 0, "Number of migrations to execute")
	migrateUpCmd.Flags().StringP("driver", "d", "", "Data Source Name")
	migrateUpCmd.Flags().StringP("dsn", "u", "", "Data Source Name")
	migrateUpCmd.Flags().StringSlice("path", nil, "Select migration paths (repeatable)")
	migrateUpCmd.Flags().String("timeout", "", "Bound the run (the whole batch, one transaction): a duration such as 90s or 15m, 0 for none; default MIGRATION_TIMEOUT, else 10m")

	migrateDownCmd.Flags().IntP("step", "s", 0, "Number of migrations to execute")
	migrateDownCmd.Flags().StringP("driver", "d", "", "Driver Name")
	migrateDownCmd.Flags().StringP("dsn", "u", "", "Data Source Name")
	migrateDownCmd.Flags().StringSlice("path", nil, "Select migration paths (repeatable)")
	migrateDownCmd.Flags().String("timeout", "", "Bound the run (the whole batch, one transaction): a duration such as 90s or 15m, 0 for none; default MIGRATION_TIMEOUT, else 10m")

	migrateFreshCmd.Flags().StringP("driver", "d", "", "Driver Name")
	migrateFreshCmd.Flags().StringP("dsn", "u", "", "Data Source Name")
	migrateFreshCmd.Flags().StringSlice("path", nil, "Select migration paths (repeatable)")
	migrateFreshCmd.Flags().String("timeout", "", "Bound the run (the whole batch, one transaction): a duration such as 90s or 15m, 0 for none; default MIGRATION_TIMEOUT, else 10m")

	// Add "--driver" and "--dsn" flags to "status" command
	migrateStatusCmd.Flags().StringP("driver", "d", "", "Driver Name")
	migrateStatusCmd.Flags().StringP("dsn", "u", "", "Data Source Name")
	migrateStatusCmd.Flags().StringSlice("path", nil, "Select migration paths (repeatable)")

	// Add "create", "status", "up" and "down" commands to the "migrate" command
	MigrateCmd.AddCommand(migrateUpCmd, migrateDownCmd, migrateFreshCmd, migrateCreateCmd, migrateStatusCmd)
}
