package bunconnector

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lemmego.org/gpa"
)

func TestBunDSNBuildersAndSupportedDrivers(t *testing.T) {
	base := gpa.Config{Host: "db", Port: 5432, Username: "app", Password: "secret", Database: "fieldbubble"}
	if got := buildPostgresDSN(gpa.Config{ConnectionURL: "postgres://ready"}); got != "postgres://ready" {
		t.Fatalf("postgres URL = %q", got)
	}
	base.SSL = gpa.SSLConfig{Enabled: true, Mode: "verify-full", CertFile: "client.crt", KeyFile: "client.key", CAFile: "root.crt"}
	if got := buildPostgresDSN(base); !strings.Contains(got, "sslmode=verify-full") || !strings.Contains(got, "sslcert=client.crt") || !strings.Contains(got, "sslkey=client.key") || !strings.Contains(got, "sslrootcert=root.crt") {
		t.Fatalf("postgres SSL DSN = %q", got)
	}
	if got := buildMySQLDSN(gpa.Config{ConnectionURL: "mysql://ready"}); got != "mysql://ready" {
		t.Fatalf("mysql URL = %q", got)
	}
	if got := buildMySQLDSN(base); !strings.Contains(got, "charset=utf8mb4") || !strings.Contains(got, "tls=verify-full") {
		t.Fatalf("mysql DSN = %q", got)
	}
	if got := SupportedDrivers(); len(got) != 5 || got[0] != "postgres" || got[len(got)-1] != "sqlite3" {
		t.Fatalf("supported drivers = %v", got)
	}
}

func TestBunConnectionConstructors(t *testing.T) {
	for _, driver := range []string{"sqlite", "sqlite3"} {
		connection, err := NewBunConnection(gpa.Config{Driver: driver, Database: filepath.Join(t.TempDir(), "queue.db"), MaxOpenConns: 2})
		if err != nil {
			t.Fatalf("%s connection: %v", driver, err)
		}
		if err := connection.DB.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := openSQLite(gpa.Config{ConnectionURL: filepath.Join(t.TempDir(), "url.db")}); err != nil {
		t.Fatal(err)
	}
	if _, err := openSQLite(gpa.Config{Driver: "bad"}); err != nil {
		t.Fatalf("sql.Open is lazy, so an unknown DSN is returned without connecting: %v", err)
	}
	if _, err := NewBunConnection(gpa.Config{Driver: "unsupported"}); err == nil {
		t.Fatal("unsupported driver should fail")
	}
}

func TestBunProviderOptionsAndModelGeneration(t *testing.T) {
	provider := &Provider{}
	if provider.WithGPAConfig(gpa.Config{Driver: "sqlite"}) != provider {
		t.Fatal("WithGPAConfig should support chaining")
	}
	root := t.TempDir()
	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldDir) })
	if err := os.WriteFile("go.mod", []byte("module example.com/coverage\n\ngo 1.24\n"), 0600); err != nil {
		t.Fatal(err)
	}
	model := NewModelGenerator(&ModelConfig{Name: "worker", Fields: []*ModelField{{Name: "name", Type: "string"}}})
	if err := model.Generate([]byte("// extension")); err != nil {
		t.Fatal(err)
	}
	if generated, err := os.ReadFile(filepath.Join("internal", "models", "worker.go")); err != nil || !strings.Contains(string(generated), "// extension") {
		t.Fatalf("generated model = %q, err=%v", generated, err)
	}
	repo := NewRepoGenerator(&RepoConfig{Name: "worker"})
	if err := repo.Generate([]byte("// repository extension")); err != nil {
		t.Fatal(err)
	}
	if generated, err := os.ReadFile(filepath.Join("internal", "repos", "worker_repo.go")); err != nil || !strings.Contains(string(generated), "// repository extension") {
		t.Fatalf("generated repository = %q, err=%v", generated, err)
	}
}
