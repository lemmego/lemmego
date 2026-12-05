package gormconnector

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/gorm"
	"lemmego.org/gpa"
)

func TestGormDSNBuildersAndSupportedDrivers(t *testing.T) {
	base := gpa.Config{Host: "db", Port: 5432, Username: "app", Password: "secret", Database: "fieldbubble"}
	if got := buildPostgresDSN(gpa.Config{ConnectionURL: "postgres://ready"}); got != "postgres://ready" {
		t.Fatalf("postgres URL = %q", got)
	}
	if got := buildPostgresDSN(base); !strings.Contains(got, "dbname=fieldbubble") || !strings.Contains(got, "sslmode=disable") {
		t.Fatalf("postgres DSN = %q", got)
	}
	base.SSL = gpa.SSLConfig{Enabled: true, Mode: "verify-full", CertFile: "client.crt", KeyFile: "client.key", CAFile: "root.crt"}
	if got := buildPostgresDSN(base); !strings.Contains(got, "sslmode=verify-full") || !strings.Contains(got, "sslcert=client.crt") || !strings.Contains(got, "sslkey=client.key") || !strings.Contains(got, "sslrootcert=root.crt") {
		t.Fatalf("postgres SSL DSN = %q", got)
	}
	if got := buildMySQLDSN(gpa.Config{ConnectionURL: "mysql://ready"}); got != "mysql://ready" {
		t.Fatalf("mysql URL = %q", got)
	}
	base.SSL = gpa.SSLConfig{Enabled: true, Mode: "preferred"}
	if got := buildMySQLDSN(base); !strings.Contains(got, "charset=utf8mb4") || !strings.Contains(got, "tls=preferred") {
		t.Fatalf("mysql DSN = %q", got)
	}
	if got := buildSQLServerDSN(gpa.Config{ConnectionURL: "sqlserver://ready"}); got != "sqlserver://ready" {
		t.Fatalf("sqlserver URL = %q", got)
	}
	if got := buildSQLServerDSN(base); !strings.Contains(got, "database=fieldbubble") {
		t.Fatalf("sqlserver DSN = %q", got)
	}
	if got := SupportedDrivers(); len(got) != 7 || got[0] != "postgres" || got[len(got)-1] != "mssql" {
		t.Fatalf("supported drivers = %v", got)
	}
}

func TestGormConnectionSupportsSQLiteAndRejectsUnknownDriver(t *testing.T) {
	connection, err := NewGormConnection(gpa.Config{
		Driver: "sqlite", Database: filepath.Join(t.TempDir(), "orm.db"),
		MaxOpenConns: 3, MaxIdleConns: 2,
		Options: map[string]any{"gorm": map[string]any{"log_level": "silent", "singular_table": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := connection.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if sqlDB.Stats().MaxOpenConnections != 3 {
		t.Fatalf("max open connections = %d, want 3", sqlDB.Stats().MaxOpenConnections)
	}
	if _, err := NewGormConnection(gpa.Config{Driver: "unknown"}); err == nil {
		t.Fatal("unsupported driver should fail")
	}
}

func TestGormProviderOptionsAndModelGeneration(t *testing.T) {
	provider := &Provider{}
	if provider.WithGPAConfig(gpa.Config{Driver: "sqlite"}) != provider {
		t.Fatal("WithGPAConfig should support chaining")
	}
	ormConfig := &gorm.Config{}
	if provider.WithGORMConfig(ormConfig) != provider || provider.gormConfig != ormConfig {
		t.Fatal("WithGORMConfig did not retain the config")
	}
	tags := NewDBTagBuilder(nil, "gorm").Add("primaryKey", "").Add("column", "worker_id").Build()
	if tags != `gorm:"primaryKey,column:worker_id"` {
		t.Fatalf("built tags = %q", tags)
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
