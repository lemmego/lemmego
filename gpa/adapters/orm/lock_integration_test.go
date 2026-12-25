package gpaorm

import (
	"context"
	"os"
	"testing"

	"database/sql"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"lemmego.org/gpa"
	"lemmego.org/orm"
)

// GpaOrmLock has a table of its own, created and dropped by the test.
type GpaOrmLock struct {
	ID     int    `orm:"primaryKey;autoIncrement" gorm:"primaryKey" bun:"id,pk,autoincrement" db:"id"`
	Status string `orm:"column:status" db:"status"`
}

var gpaLockDDL = map[string][]string{
	"pgx":   {"DROP TABLE IF EXISTS gpa_orm_locks", "CREATE TABLE gpa_orm_locks (id SERIAL PRIMARY KEY, status TEXT NOT NULL)"},
	"mysql": {"DROP TABLE IF EXISTS gpa_orm_locks", "CREATE TABLE gpa_orm_locks (id INT AUTO_INCREMENT PRIMARY KEY, status VARCHAR(32) NOT NULL) ENGINE=InnoDB"},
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
		{"postgres", "ORM_POSTGRES_DSN", "pgx"},
		{"mysql", "ORM_MYSQL_DSN", "mysql"},
		// A MariaDB server: the MySQL driver and DDL, the MariaDB dialect.
		{"mariadb", "ORM_MARIADB_DSN", "mysql"},
	} {
		t.Run(b.name, func(t *testing.T) {
			dsn := os.Getenv(b.env)
			if dsn == "" {
				t.Skipf("set %s to run the %s integration tests", b.env, b.name)
			}
			ctx := context.Background()
			repo, exec := openORMLockRepo(t, b.name, b.driver, dsn)
			t.Cleanup(func() { exec("DROP TABLE IF EXISTS gpa_orm_locks") })
			for _, statement := range append(gpaLockDDL[b.driver], "INSERT INTO gpa_orm_locks (status) VALUES ('queued'), ('queued')") {
				exec(statement)
			}

			if _, err := repo.Query(ctx, gpa.Lock(gpa.LockForUpdate)); !gpa.IsErrorType(err, gpa.ErrorTypeTransaction) {
				t.Fatalf("a lock outside a transaction answered %v, want a transaction error", err)
			}

			err := repo.Transaction(ctx, func(tx gpa.Transaction[GpaOrmLock]) error {
				held, err := tx.Query(ctx, gpa.Where("id", gpa.OpEqual, 1), gpa.Lock(gpa.LockForUpdate))
				if err != nil || len(held) != 1 {
					t.Fatalf("locking read: %v, %d rows", err, len(held))
				}
				// Each in a transaction of its own: on Postgres a failed
				// statement aborts the transaction it ran in.
				taken := repo.Transaction(ctx, func(other gpa.Transaction[GpaOrmLock]) error {
					_, err := other.Query(ctx, gpa.Where("id", gpa.OpEqual, 1), gpa.Lock(gpa.LockUpdateNoWait))
					return err
				})
				if taken == nil {
					t.Error("a NOWAIT read took a row another transaction holds FOR UPDATE")
				}
				return repo.Transaction(ctx, func(other gpa.Transaction[GpaOrmLock]) error {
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

func openORMLockRepo(t *testing.T, server, driver, dsn string) (gpa.MigratableRepository[GpaOrmLock], func(string)) {
	t.Helper()
	sqlDB, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	dialect := map[string]orm.Dialect{"postgres": orm.Postgres(), "mysql": orm.MySQL(), "mariadb": orm.MariaDB()}[server]
	exec := func(statement string) {
		if _, err := sqlDB.Exec(statement); err != nil {
			t.Fatalf("%v\nSQL: %s", err, statement)
		}
	}
	return GetRepository[GpaOrmLock](New(orm.Open(sqlDB, dialect))), exec
}
