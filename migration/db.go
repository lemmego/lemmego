package migration

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"lemmego.org/db/dbdriver"
	"lemmego.org/db/dbserver"
)

// NewDB creates a new database connection.
//
// The driver must be registered, which means your application blank-imports
// it — this package does not, and that is deliberate. It used to import
// sqlite, MySQL and Postgres together, so every project linked all three and
// paid for the two it had never configured; the pure-Go sqlite driver alone
// is twenty-nine packages of translated libc.
//
//	import _ "github.com/jackc/pgx/v5/stdlib" // or
//	import _ "github.com/glebarez/go-sqlite"
//	import _ "github.com/go-sql-driver/mysql"
//
// A missing driver fails here rather than later, on every environment at
// once, with a message naming the forgotten import.
func NewDB(dsn string, driverName string) *sql.DB {
	fmt.Println("Connecting to database...")
	fmt.Println("DSN:", RedactDSN(dsn))

	db, err := dbdriver.Open(registeredName(driverName), dsn)
	if err != nil {
		log.Fatal("Unable to connect to database: ", err.Error())
	}

	if err := db.Ping(); err != nil {
		log.Fatal("Unable to ping the database: ", err.Error())
	}

	// The application refuses to boot on a MariaDB server configured as
	// mysql, or the reverse; a deploy that migrates first should stop here,
	// with the same instruction, rather than migrate and then fail to boot.
	if err := dbserver.Verify(context.Background(), db, driverName); err != nil {
		log.Fatal("Refusing to migrate: ", err.Error())
	}

	fmt.Println("Database connected!")

	return db
}

// keyValuePassword matches a password in a key=value DSN, quoted or not.
var keyValuePassword = regexp.MustCompile(`(?i)(\bpassword\s*=\s*)('(?:[^'\\]|\\.)*'|\S+)`)

// RedactDSN hides the password in a data source name, for printing. It
// understands the three shapes a DSN comes in — a URL
// (postgres://user:pass@host/db), the MySQL driver's
// user:pass@tcp(host)/db, and key=value pairs (password=...) — and returns
// anything else unchanged, which is right for a SQLite path.
//
// The connection string goes to whatever collects the process's output, a
// deploy log above all, so printing it whole publishes the password.
func RedactDSN(dsn string) string {
	const hidden = "xxxxx"
	if strings.Contains(dsn, "://") {
		if u, err := url.Parse(dsn); err == nil && u.User != nil {
			if _, has := u.User.Password(); has {
				u.User = url.UserPassword(u.User.Username(), hidden)
				return u.String()
			}
		}
		return dsn
	}
	if keyValuePassword.MatchString(dsn) {
		return keyValuePassword.ReplaceAllString(dsn, "${1}"+hidden)
	}
	// user:password@protocol(address)/dbname?params — the password runs to
	// the last @ before the parameters, so it may contain @ itself.
	base, params, hasParams := strings.Cut(dsn, "?")
	at := strings.LastIndex(base, "@")
	if at < 0 {
		return dsn
	}
	colon := strings.Index(base[:at], ":")
	if colon < 0 {
		return dsn
	}
	redacted := base[:colon+1] + hidden + base[at:]
	if hasParams {
		redacted += "?" + params
	}
	return redacted
}

// registeredName is the name to open driver through. Every spelling of
// Postgres is opened through pgx, which registers "pgx" (see dbdriver) —
// even where another driver has registered "postgres". Any other name
// database/sql knows is used as it is; an alias it does not is opened
// through the driver its dialect's canonical name registers —
// DB_DRIVER=mariadb through the MySQL driver's "mysql". It used to be passed
// as it was, and sql.Open refused the alias as an unknown driver.
func registeredName(driver string) string {
	if dbdriver.IsPostgres(driver) {
		return dbdriver.Postgres
	}
	if slices.Contains(sql.Drivers(), driver) {
		return driver
	}
	if dialect, ok := NormaliseDialect(driver); ok && !strings.EqualFold(strings.TrimSpace(driver), "libsql") {
		return dialect
	}
	return driver
}
