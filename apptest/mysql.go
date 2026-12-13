package apptest

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"lemmego.org/config"

	// The MySQL driver, registered here for the reason the Postgres one is:
	// this package opens "mysql" by name as the implementation of
	// WithScratchDB, and a caller cannot be expected to blank-import a driver
	// to make a harness's internals work.
	"github.com/go-sql-driver/mysql"
)

// mysqlAdminDSN builds a go-sql-driver DSN for the MySQL server a connection
// block names. Like the ORM connector it asks for parseTime unless the block
// says otherwise; the driver's default location is already UTC.
func mysqlAdminDSN(t testingT, selected string, conn config.M) string {
	t.Helper()

	host, _ := conn["host"].(string)
	database, _ := conn["database"].(string)
	if raw, _ := conn["url"].(string); raw != "" && (host == "" || database == "") {
		dsn, err := mysqlDSN(raw, "")
		if err != nil {
			t.Fatalf("apptest: sql.connections.%s url: %v", selected, err)
			return ""
		}
		return dsn
	}
	if host == "" || database == "" {
		t.Fatalf("apptest: sql.connections.%s needs host and database (or a url); under a test binary these come from %s",
			selected, config.DotEnvTestFile)
		return ""
	}

	query := url.Values{}
	if options, _ := conn["options"].(config.M); options != nil {
		for key, value := range options {
			query.Set(key, fmt.Sprint(value))
		}
	}
	if params, _ := conn["params"].(string); params != "" {
		values, err := url.ParseQuery(strings.TrimPrefix(params, "?"))
		if err != nil {
			t.Fatalf("apptest: sql.connections.%s params: %v", selected, err)
			return ""
		}
		for key := range values {
			query.Set(key, values.Get(key))
		}
	}

	cfg, err := parseMySQL("tcp", net.JoinHostPort(host, mysqlPort(conn["port"])), database, query)
	if err != nil {
		t.Fatalf("apptest: sql.connections.%s: %v", selected, err)
		return ""
	}
	cfg.User = firstString(conn, "user", "username")
	cfg.Passwd, _ = conn["password"].(string)
	return cfg.FormatDSN()
}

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

func firstString(conn config.M, keys ...string) string {
	for _, key := range keys {
		if value, _ := conn[key].(string); value != "" {
			return value
		}
	}
	return ""
}
