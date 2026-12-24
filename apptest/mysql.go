package apptest

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	// The MySQL driver, registered here for the reason the Postgres one is:
	// this package opens "mysql" by name as the implementation of
	// WithScratchDB, and a caller cannot be expected to blank-import a driver
	// to make a harness's internals work.
	"github.com/go-sql-driver/mysql"
)

// mysqlDSN reads a MySQL DSN in either form the framework accepts — the
// driver's user:pass@tcp(host:port)/db?params or a mysql:// URL — and
// returns it in the driver's form, naming database when one is given.
func mysqlDSN(dsn, database string) (string, error) {
	var cfg *mysql.Config
	if strings.HasPrefix(dsn, "mysql://") {
		parsed, err := url.Parse(dsn)
		if err != nil {
			return "", err
		}
		cfg, err = parseMySQL("tcp", net.JoinHostPort(parsed.Hostname(), mysqlPort(parsed.Port())),
			strings.TrimPrefix(parsed.Path, "/"), parsed.Query())
		if err != nil {
			return "", err
		}
		if parsed.User != nil {
			cfg.User = parsed.User.Username()
			cfg.Passwd, _ = parsed.User.Password()
		}
	} else {
		var err error
		if cfg, err = mysql.ParseDSN(dsn); err != nil {
			return "", err
		}
	}
	if database != "" {
		cfg.DBName = database
	}
	return cfg.FormatDSN(), nil
}

// mysqlWithoutDatabase is a driver DSN with no database selected, which is
// how the server is asked to create and drop one.
func mysqlWithoutDatabase(dsn string) (string, error) {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		return "", err
	}
	cfg.DBName = ""
	return cfg.FormatDSN(), nil
}

// parseMySQL hands the query to the driver's own parser, so parseTime, loc and
// the rest are typed as the driver types them, then asks for parseTime when
// the query did not say.
func parseMySQL(network, addr, database string, query url.Values) (*mysql.Config, error) {
	if query.Get("parseTime") == "" {
		query.Set("parseTime", "true")
	}
	return mysql.ParseDSN(fmt.Sprintf("%s(%s)/%s?%s", network, addr, database, query.Encode()))
}

// mysqlURL points a connection's url — a mysql:// URL or a driver DSN — at
// another database, keeping its form.
func mysqlURL(raw, database string) (string, error) {
	if strings.HasPrefix(raw, "mysql://") {
		parsed, err := url.Parse(raw)
		if err != nil {
			return "", err
		}
		parsed.Path = "/" + database
		return parsed.String(), nil
	}
	return mysqlDSN(raw, database)
}

func mysqlPort(value any) string {
	switch port := value.(type) {
	case int:
		if port > 0 {
			return strconv.Itoa(port)
		}
	case string:
		if port != "" {
			return port
		}
	}
	return "3306"
}
