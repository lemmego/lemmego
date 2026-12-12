package migration

import (
	"database/sql"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"strings"
)

// NewDB creates a new database connection.
//
// The driver must be registered, which means your application blank-imports
// it — this package does not, and that is deliberate. It used to import
// sqlite, MySQL and Postgres together, so every project linked all three and
// paid for the two it had never configured; the pure-Go sqlite driver alone
// is twenty-nine packages of translated libc.
//
//	import _ "github.com/lib/pq"            // or
//	import _ "github.com/glebarez/go-sqlite"
//	import _ "github.com/go-sql-driver/mysql"
//
// A missing driver fails here rather than later, on every environment at
// once, with database/sql's own message naming the forgotten import.
func NewDB(dsn string, driverName string) *sql.DB {
	fmt.Println("Connecting to database...")
	fmt.Println("DSN:", RedactDSN(dsn))

	db, err := sql.Open(driverName, dsn)
	if err != nil {
		log.Fatal("Unable to connect to database: ", err.Error())
	}

	if err := db.Ping(); err != nil {
		log.Fatal("Unable to ping the database: ", err.Error())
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
