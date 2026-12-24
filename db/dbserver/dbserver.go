// Package dbserver asks a MySQL-family server what it is, and refuses a
// configured driver that does not match it.
//
// MySQL and MariaDB answer the same wire protocol and the same Go driver, so
// nothing stops an application from connecting to MariaDB with DB_DRIVER=mysql
// — and nothing tells it that it has. The two dialects differ where it hurts:
// MySQL's upserts name the incoming row with INSERT … AS orm_new, its shared
// lock is FOR SHARE and it can lock the rows of named tables (FOR UPDATE OF),
// all of which MariaDB refuses as a syntax error; and its statement time limit
// is a MAX_EXECUTION_TIME optimizer hint, which MariaDB reads as a comment, so
// a query meant to be stopped runs unbounded instead. An application in that
// state boots, serves most pages, and fails on the particular queries that use
// those clauses.
//
// Verify is the one check every connector runs once, when it opens its pool:
// one round trip asking for VERSION() and @@version_comment.
//
// The package depends on database/sql alone, so the migration module, the
// configuration and the GPA adapters can each call it.
package dbserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// Product is the database server a MySQL-protocol connection reached.
type Product string

const (
	MySQL   Product = "MySQL"
	MariaDB Product = "MariaDB"
	// TiDB speaks MySQL's protocol and reports a MySQL version number that
	// says nothing about which MySQL features it has, so its version is not
	// held to MySQL's minimum.
	TiDB Product = "TiDB"
)

// Minimum versions the dialects need.
//
// MySQL 8.0.19 is the first with the row alias of INSERT … AS orm_new ON
// DUPLICATE KEY UPDATE, which the ORM's upserts write; FOR SHARE, NOWAIT,
// SKIP LOCKED and FOR UPDATE OF arrived earlier, in 8.0.1. MariaDB 10.6 is
// the first with SKIP LOCKED, which the queue's workers claim jobs with.
var (
	MinMySQL   = Version{8, 0, 19}
	MinMariaDB = Version{10, 6, 0}
)

// ErrMismatch is the error a server that is not what the configured driver
// says answers to errors.Is; ErrTooOld is an older server than the dialect
// needs. Both are *Error.
var (
	ErrMismatch = errors.New("dbserver: the server does not match the configured driver")
	ErrTooOld   = errors.New("dbserver: the server is older than the dialect needs")
)

// Version is a server version's leading numbers.
type Version struct{ Major, Minor, Patch int }

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch) }

// Less reports whether v is older than other.
func (v Version) Less(other Version) bool {
	if v.Major != other.Major {
		return v.Major < other.Major
	}
	if v.Minor != other.Minor {
		return v.Minor < other.Minor
	}
	return v.Patch < other.Patch
}

// Server is what a MySQL-protocol server said it is.
type Server struct {
	Product Product
	// Raw is VERSION() as the server answered it: 8.4.3,
	// 10.11.6-MariaDB-ubu2204.
	Raw string
	// Version is Raw's leading numbers. Complete is false when Raw did not
	// carry all three, and then the version is not checked.
	Version  Version
	Complete bool
}

// String is the product and its version: "MariaDB 10.11.20".
func (s Server) String() string {
	if s.Complete {
		return string(s.Product) + " " + s.Version.String()
	}
	return string(s.Product) + " " + s.Raw
}

// Error is a server Verify refuses, with the instruction that fixes it.
type Error struct {
	// Driver is the configured driver, as written.
	Driver string
	Server Server
	kind   error
	msg    string
}

func (e *Error) Error() string { return e.msg }

// Is matches ErrMismatch or ErrTooOld.
func (e *Error) Is(target error) bool { return target == e.kind }

// family is the MySQL-protocol driver a configured name means: "mysql",
// "mariadb", or "" for any other database.
func family(driver string) string {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "mysql":
		return "mysql"
	case "mariadb":
		return "mariadb"
	}
	return ""
}

// Checks reports whether Verify has anything to ask a server configured as
// driver: true for mysql and mariadb, false for every other database.
func Checks(driver string) bool { return family(driver) != "" }

// Detect asks the server what it is: one query, for VERSION() and
// @@version_comment.
//
// MariaDB is recognised by either. Its VERSION() carries "MariaDB" unless an
// administrator replaced it with the version option, and its version comment
// names it ("mariadb.org binary distribution") on every build seen; MySQL's
// comment is the packager's ("MySQL Community Server - GPL", "Homebrew").
func Detect(ctx context.Context, db *sql.DB) (Server, error) {
	var version, comment sql.NullString
	if err := db.QueryRowContext(ctx, "SELECT VERSION(), @@version_comment").Scan(&version, &comment); err != nil {
		return Server{}, err
	}
	return Parse(version.String, comment.String), nil
}

// Parse reads a server from VERSION() and @@version_comment.
func Parse(version, comment string) Server {
	s := Server{Product: MySQL, Raw: version}
	switch {
	case strings.Contains(strings.ToLower(version), "mariadb"), strings.Contains(strings.ToLower(comment), "mariadb"):
		s.Product = MariaDB
		// A replication client sees MariaDB's version prefixed 5.5.5- for
		// the sake of MySQL clients that check for 5.x; VERSION() does
		// not usually carry it, but strip it where it does.
		version = strings.TrimPrefix(version, "5.5.5-")
	case strings.Contains(strings.ToLower(version), "tidb"), strings.Contains(strings.ToLower(comment), "tidb"):
		s.Product = TiDB
	}
	s.Version, s.Complete = parseVersion(version)
	return s
}

// parseVersion reads the leading major.minor.patch of version.
func parseVersion(version string) (Version, bool) {
	end := strings.IndexFunc(version, func(r rune) bool { return r != '.' && (r < '0' || r > '9') })
	if end >= 0 {
		version = version[:end]
	}
	parts := strings.Split(version, ".")
	var numbers [3]int
	found := 0
	for i := 0; i < len(parts) && i < 3; i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil {
			break
		}
		numbers[i] = n
		found++
	}
	return Version{numbers[0], numbers[1], numbers[2]}, found == 3
}

// Check reports whether a server can run what driver's dialect writes: nil,
// or an *Error naming the fix.
//
// A driver other than mysql or mariadb is never refused. A MariaDB server
// configured as mysql, or a MySQL (or TiDB) one configured as mariadb, is
// ErrMismatch; a server older than MinMySQL or MinMariaDB is ErrTooOld.
func Check(driver string, s Server) error {
	switch family(driver) {
	case "mysql":
		if s.Product == MariaDB {
			return &Error{Driver: driver, Server: s, kind: ErrMismatch, msg: fmt.Sprintf(
				"the database server is %s, but DB_DRIVER is %s; set DB_DRIVER=mariadb. "+
					"MariaDB refuses the SQL the MySQL dialect writes for upserts (INSERT … AS orm_new) and shared locks (FOR SHARE, FOR UPDATE OF), "+
					"and ignores its statement time limit (MAX_EXECUTION_TIME)", s, driver)}
		}
		if s.Product == MySQL && s.Complete && s.Version.Less(MinMySQL) {
			return &Error{Driver: driver, Server: s, kind: ErrTooOld, msg: fmt.Sprintf(
				"the database server is %s; the MySQL dialect needs MySQL %s or later, the first with the row alias its upserts write (INSERT … AS orm_new)",
				s, MinMySQL)}
		}
	case "mariadb":
		if s.Product != MariaDB {
			fix := "set DB_DRIVER=mysql"
			if s.Product == TiDB {
				fix = "TiDB is not MariaDB; set DB_DRIVER=mysql"
			}
			return &Error{Driver: driver, Server: s, kind: ErrMismatch, msg: fmt.Sprintf(
				"the database server is %s, but DB_DRIVER is %s; %s. "+
					"The MariaDB dialect writes LOCK IN SHARE MODE and SET STATEMENT max_statement_time, which MySQL refuses",
				s, driver, fix)}
		}
		if s.Complete && s.Version.Less(MinMariaDB) {
			return &Error{Driver: driver, Server: s, kind: ErrTooOld, msg: fmt.Sprintf(
				"the database server is %s; the MariaDB dialect needs MariaDB %s or later, the first with SKIP LOCKED",
				s, MinMariaDB.short())}
		}
	}
	return nil
}

// short is major.minor.
func (v Version) short() string { return fmt.Sprintf("%d.%d", v.Major, v.Minor) }

// Timeout bounds the round trip Verify makes when its context has no
// deadline of its own.
const Timeout = 5 * time.Second

// Verify asks the server behind db what it is, once, and refuses a driver
// that does not match it: nil, or an *Error (errors.Is ErrMismatch or
// ErrTooOld) whose message names the fix.
//
// Only mysql and mariadb are asked; any other driver returns nil without a
// round trip.
//
// A server that cannot be asked — unreachable, refusing the credentials — is
// not refused here. That is a connection problem, which every query reports
// on its own, and an application whose database starts after it has always
// booted; Verify logs a warning and returns nil, and the next boot checks
// again. Use Detect and Check to treat it otherwise.
func Verify(ctx context.Context, db *sql.DB, driver string) error {
	if !Checks(driver) || db == nil {
		return nil
	}
	if _, has := ctx.Deadline(); !has {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, Timeout)
		defer cancel()
	}
	server, err := Detect(ctx, db)
	if err != nil {
		slog.Warn("could not ask the database server which it is, so DB_DRIVER is unchecked",
			"driver", driver, "error", err)
		return nil
	}
	return Check(driver, server)
}
