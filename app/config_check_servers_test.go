package app

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"lemmego.org/config"
)

// serverSettings stands in for *db.Config: a resolved configuration that can
// ask its servers whether they are what it says.
type serverSettings struct {
	warnings []string
	problem  error
}

func (s *serverSettings) CheckServers(context.Context) ([]string, error) {
	return s.warnings, s.problem
}

// config:check asks every resolved configuration that can check its servers,
// once the configuration itself is valid: a problem fails it, a warning is
// printed and does not.
func TestConfigCheckAsksTheServers(t *testing.T) {
	run := func(s serverSettings) (int, string, string) {
		a := Configure(
			WithEnv(map[string]string{"APP_PORT": "8080"}),
			WithSettings(func(*config.Env) serverSettings { return s }),
		).(*application)
		var stdout, stderr bytes.Buffer
		code := a.runPreBootCommand([]string{"config:check"}, &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}

	code, _, stderr := run(serverSettings{problem: config.Problems{{Key: "DB_DRIVER", Value: "mysql",
		Reason: "the database server is MariaDB 10.11.20, but DB_DRIVER is mysql; set DB_DRIVER=mariadb"}}})
	if code != 1 || !strings.Contains(stderr, `DB_DRIVER="mysql"`) || !strings.Contains(stderr, "set DB_DRIVER=mariadb") {
		t.Fatalf("a server problem: exit %d, stderr %q", code, stderr)
	}

	code, stdout, stderr := run(serverSettings{warnings: []string{`connection "mysql": could not ask the database server which it is`}})
	if code != 0 || !strings.Contains(stdout, "valid") || !strings.Contains(stderr, `warning: connection "mysql": could not ask`) {
		t.Fatalf("a server warning: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}
