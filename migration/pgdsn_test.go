package migration

import (
	"testing"

	"github.com/lib/pq"
)

// The Postgres DSN keeps a value holding a space, a quote or a backslash
// whole, and a password that holds the next keyword's text stays a password.
func TestPostgresDSNKeepsEveryValueWhole(t *testing.T) {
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
