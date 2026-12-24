package migration

import (
	"os"
	"strings"
	"testing"

	"github.com/lib/pq"
)

// The Postgres DSN keeps a value holding a space, a quote or a backslash
// whole, and a password that holds the next keyword's text stays a password.
func TestPostgresDSNKeepsEveryValueWhole(t *testing.T) {
	withoutLibpqEnvironment(t)
	for _, password := range []string{"", "secret", `p@ss w'rd\#/%?&=`} {
		source := DataSource{Driver: DriverPostgres, Host: "db.internal", Port: "5433", Username: "app user", Password: password, Name: "app"}
		dsn, err := source.String()
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := pq.NewConfig(dsn)
		if err != nil {
			t.Fatalf("password %q: %v\n%s", password, err, dsn)
		}
		if cfg.Password != password || cfg.Database != "app" || cfg.User != "app user" || cfg.Host != "db.internal" || cfg.Port != 5433 {
			t.Errorf("password %q: read back user %q, password %q, database %q, host %q:%d from %s",
				password, cfg.User, cfg.Password, cfg.Database, cfg.Host, cfg.Port, dsn)
		}
	}
}

// withoutLibpqEnvironment unsets every PG* variable for the test. libpq, and
// pq.NewConfig with it, fills a value the DSN leaves out — an empty password,
// say — from PGPASSWORD and the rest, so with CI's PGPASSWORD=postgres the
// empty password read back as "postgres" and the test said more about the
// machine than about the DSN.
func withoutLibpqEnvironment(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "PG") {
			t.Setenv(name, "") // restores the value when the test ends
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
		}
	}
}
