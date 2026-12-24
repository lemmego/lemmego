package gpagorm

import (
	"context"
	"os"
	"testing"

	"lemmego.org/gpa"
)

// GpaGormLock has a table of its own, created and dropped by the test.
type GpaGormLock struct {
	ID     int    `orm:"primaryKey;autoIncrement" gorm:"primaryKey" bun:"id,pk,autoincrement" db:"id"`
	Status string `orm:"column:status" db:"status"`
}

var gpaLockDDL = map[string][]string{
	"postgres": {"DROP TABLE IF EXISTS gpa_gorm_locks", "CREATE TABLE gpa_gorm_locks (id SERIAL PRIMARY KEY, status TEXT NOT NULL)"},
	"mysql":    {"DROP TABLE IF EXISTS gpa_gorm_locks", "CREATE TABLE gpa_gorm_locks (id INT AUTO_INCREMENT PRIMARY KEY, status VARCHAR(32) NOT NULL) ENGINE=InnoDB"},
}

// A Lock option used to be refused by this adapter or ignored by the others.
// It is applied now: inside a transaction it holds the row, so a second
// transaction's NOWAIT read of it fails, and outside one it is refused.
//
//	ORM_POSTGRES_DSN='postgres://user@127.0.0.1:5432/lemmego_orm_test?sslmode=disable'
//	ORM_MYSQL_DSN='root@tcp(127.0.0.1:3306)/lemmego_orm_test?parseTime=true'
//	ORM_MARIADB_DSN='root@tcp(127.0.0.1:3307)/lemmego_orm_test?parseTime=true'
func TestIntegrationLockOptionHoldsTheRow(t *testing.T) {
	for _, b := range []struct{ name, env, driver string }{
		{"postgres", "ORM_POSTGRES_DSN", "postgres"},
		{"mysql", "ORM_MYSQL_DSN", "mysql"},
		// A MariaDB server, through the MySQL driver and its DDL, with the
		// MariaDB dialect: opened as mysql, the adapter refuses it.
		{"mariadb", "ORM_MARIADB_DSN", "mariadb"},
	} {
		t.Run(b.name, func(t *testing.T) {
			dsn := os.Getenv(b.env)
			if dsn == "" {
				t.Skipf("set %s to run the %s integration tests", b.env, b.name)
			}
			ctx := context.Background()
			repo, exec := openGormLockRepo(t, b.driver, dsn)
			t.Cleanup(func() { exec("DROP TABLE IF EXISTS gpa_gorm_locks") })
			for _, statement := range append(gpaLockDDL[ddlFamily(b.driver)], "INSERT INTO gpa_gorm_locks (status) VALUES ('queued'), ('queued')") {
				exec(statement)
			}

			if _, err := repo.Query(ctx, gpa.Lock(gpa.LockForUpdate)); !gpa.IsErrorType(err, gpa.ErrorTypeTransaction) {
				t.Fatalf("a lock outside a transaction answered %v, want a transaction error", err)
			}

			err := repo.Transaction(ctx, func(tx gpa.Transaction[GpaGormLock]) error {
				held, err := tx.Query(ctx, gpa.Where("id", gpa.OpEqual, 1), gpa.Lock(gpa.LockForUpdate))
				if err != nil || len(held) != 1 {
					t.Fatalf("locking read: %v, %d rows", err, len(held))
				}
				// Each in a transaction of its own: on Postgres a failed
				// statement aborts the transaction it ran in.
				taken := repo.Transaction(ctx, func(other gpa.Transaction[GpaGormLock]) error {
					_, err := other.Query(ctx, gpa.Where("id", gpa.OpEqual, 1), gpa.Lock(gpa.LockUpdateNoWait))
					return err
				})
				if taken == nil {
					t.Error("a NOWAIT read took a row another transaction holds FOR UPDATE")
				}
				return repo.Transaction(ctx, func(other gpa.Transaction[GpaGormLock]) error {
					if _, err := other.Query(ctx, gpa.Where("id", gpa.OpEqual, 2), gpa.Lock(gpa.LockUpdateNoWait)); err != nil {
						t.Errorf("a NOWAIT read of a free row failed: %v", err)
					}
					return nil
				})
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func openGormLockRepo(t *testing.T, driver, dsn string) (gpa.MigratableRepository[GpaGormLock], func(string)) {
	t.Helper()
	provider, err := NewProvider(gpa.Config{Driver: driver, ConnectionURL: dsn,
		Options: map[string]any{"gorm": map[string]any{"log_level": "silent"}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { provider.Close() })
	exec := func(statement string) {
		if err := provider.db.Exec(statement).Error; err != nil {
			t.Fatalf("%v\nSQL: %s", err, statement)
		}
	}
	return provider.Repository[GpaGormLock](), exec
}

// SQLite has no row locks, and its GORM dialect drops a locking clause
// without a word, so a lock there is refused rather than run unlocked.
func TestLockOptionIsRefusedOnSQLite(t *testing.T) {
	provider, err := NewProvider(gpa.Config{Driver: "sqlite", Database: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	defer provider.Close()
	ctx := context.Background()
	repo := provider.Repository[GpaGormLock]()
	err = repo.Transaction(ctx, func(tx gpa.Transaction[GpaGormLock]) error {
		_, err := tx.Query(ctx, gpa.Lock(gpa.LockForUpdate))
		return err
	})
	if !gpa.IsErrorType(err, gpa.ErrorTypeUnsupported) {
		t.Fatalf("a lock on SQLite answered %v, want unsupported", err)
	}
}

// ddlFamily is the DDL a driver's server takes: MariaDB's is MySQL's.
func ddlFamily(driver string) string {
	if driver == "mariadb" {
		return "mysql"
	}
	return driver
}

// A shared lock is FOR SHARE on PostgreSQL and MySQL, and LOCK IN SHARE MODE
// on MariaDB, which refuses FOR SHARE as a syntax error. Inside a
// transaction it holds the row against a writer — a NOWAIT FOR UPDATE read
// of it fails — and not against another shared lock.
func TestIntegrationShareLockHoldsTheRowOnEveryServer(t *testing.T) {
	for _, b := range []struct{ name, env, driver string }{
		{"postgres", "ORM_POSTGRES_DSN", "postgres"},
		{"mysql", "ORM_MYSQL_DSN", "mysql"},
		{"mariadb", "ORM_MARIADB_DSN", "mariadb"},
	} {
		t.Run(b.name, func(t *testing.T) {
			dsn := os.Getenv(b.env)
			if dsn == "" {
				t.Skipf("set %s to run the %s integration tests", b.env, b.name)
			}
			ctx := context.Background()
			repo, exec := openGormLockRepo(t, b.driver, dsn)
			t.Cleanup(func() { exec("DROP TABLE IF EXISTS gpa_gorm_locks") })
			for _, statement := range append(gpaLockDDL[ddlFamily(b.driver)], "INSERT INTO gpa_gorm_locks (status) VALUES ('queued'), ('queued')") {
				exec(statement)
			}

			err := repo.Transaction(ctx, func(tx gpa.Transaction[GpaGormLock]) error {
				held, err := tx.Query(ctx, gpa.Where("id", gpa.OpEqual, 1), gpa.Lock(gpa.LockForShare))
				if err != nil || len(held) != 1 {
					t.Fatalf("shared locking read: %v, %d rows", err, len(held))
				}
				if err := repo.Transaction(ctx, func(other gpa.Transaction[GpaGormLock]) error {
					_, err := other.Query(ctx, gpa.Where("id", gpa.OpEqual, 1), gpa.Lock(gpa.LockShared))
					return err
				}); err != nil {
					t.Errorf("a second shared lock of the row failed: %v", err)
				}
				taken := repo.Transaction(ctx, func(other gpa.Transaction[GpaGormLock]) error {
					_, err := other.Query(ctx, gpa.Where("id", gpa.OpEqual, 1), gpa.Lock(gpa.LockUpdateNoWait))
					return err
				})
				if taken == nil {
					t.Error("a NOWAIT FOR UPDATE read took a row another transaction holds with a shared lock")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
