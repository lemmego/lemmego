package migration

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

func TestRedactDSNHidesEveryPasswordShape(t *testing.T) {
	cases := []struct{ dsn, secret, want string }{
		{"fs_go:s3cr@t@tcp(db:3306)/fs_go?parseTime=true", "s3cr@t", "fs_go:xxxxx@tcp(db:3306)/fs_go?parseTime=true"},
		{"root:pw@unix(/tmp/mysql.sock)/app", "pw", "root:xxxxx@unix(/tmp/mysql.sock)/app"},
		{"postgres://app:p%40ss@db:5432/app?sslmode=require", "p%40ss", ""},
		{"host=db user=app password='a b c' dbname=app", "a b c", "host=db user=app password=xxxxx dbname=app"},
		{"host=db password=plain dbname=app", "plain", "host=db password=xxxxx dbname=app"},
	}
	for _, tc := range cases {
		got := RedactDSN(tc.dsn)
		if strings.Contains(got, tc.secret) {
			t.Errorf("RedactDSN(%q) = %q, still contains the password", tc.dsn, got)
		}
		if tc.want != "" && got != tc.want {
			t.Errorf("RedactDSN(%q) = %q, want %q", tc.dsn, got, tc.want)
		}
	}
}

// A DSN with no password — a SQLite file, a passwordless user — is shown as is.
func TestRedactDSNLeavesPasswordlessDSNsAlone(t *testing.T) {
	for _, dsn := range []string{"./storage/app.db", "file:test.db?cache=shared&mode=memory", "root@tcp(db:3306)/app", "postgres://app@db/app"} {
		if got := RedactDSN(dsn); got != dsn {
			t.Errorf("RedactDSN(%q) = %q, want it unchanged", dsn, got)
		}
	}
}

// NewDB prints the connection it opens, and a deploy log keeps that output,
// so the password must not be in it.
func TestNewDBDoesNotPrintThePassword(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	db := NewDB("app:hunter2@tcp(db:3306)/app", "redact-fake")
	os.Stdout = stdout
	_ = w.Close()
	_ = db.Close()
	printed, _ := io.ReadAll(r)

	if strings.Contains(string(printed), "hunter2") {
		t.Fatalf("NewDB printed the password:\n%s", printed)
	}
	if !strings.Contains(string(printed), "app:xxxxx@tcp(db:3306)/app") {
		t.Fatalf("NewDB printed %q, want the redacted DSN", printed)
	}
}

// redactFakeDriver opens a connection that pings and does nothing else.
type redactFakeDriver struct{}
type redactFakeConn struct{}

func (redactFakeDriver) Open(string) (driver.Conn, error)  { return redactFakeConn{}, nil }
func (redactFakeConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (redactFakeConn) Close() error                        { return nil }
func (redactFakeConn) Begin() (driver.Tx, error)           { return nil, errors.New("unused") }
func (redactFakeConn) Ping(context.Context) error          { return nil }

func init() { sql.Register("redact-fake", redactFakeDriver{}) }
