package ormconnector

import (
	"context"
	"os"
	"testing"
	"time"

	"lemmego.org/db/dbconfig"
	"lemmego.org/db/stmtcache"
	"lemmego.org/orm"
)

type StmtLockRow struct {
	ID int `orm:"primaryKey"`
	N  int
}

func (StmtLockRow) TableName() string { return "orm_stmtcache_lock_rows" }

// A transaction holding a row lock whose next query drops the statement
// cache — every migration announces a schema change, so in a test suite
// that is any query after another test's migration — must not then wait for
// a second transaction queued on that lock. Closing a prepared statement
// takes the lock of every connection it was prepared on, and database/sql
// holds a connection's lock for the whole of a query running there: the
// first transaction waited on the second's connection while the second
// waited on the first's row, a deadlock the server cannot see, until its
// lock wait timeout failed the second with an error (MySQL 1205).
func TestIntegrationDroppingStatementsDoesNotWaitOnALockedRow(t *testing.T) {
	const lockTimeout = 5 * time.Second
	ddl := map[string][]string{
		"postgres": {
			`DROP TABLE IF EXISTS orm_stmtcache_lock_rows`,
			`CREATE TABLE orm_stmtcache_lock_rows (id INTEGER PRIMARY KEY, n INTEGER NOT NULL)`,
		},
		"mysql": {
			`DROP TABLE IF EXISTS orm_stmtcache_lock_rows`,
			`CREATE TABLE orm_stmtcache_lock_rows (id INT PRIMARY KEY, n INT NOT NULL) ENGINE=InnoDB`,
		},
	}
	// The second transaction's own lock wait is cut short, so a failure is
	// reported in seconds rather than after the server's default.
	shortLockWait := map[string]string{
		"postgres": `SET LOCAL lock_timeout = '5s'`,
		"mysql":    `SET SESSION innodb_lock_wait_timeout = 5`,
	}
	lockWaiters := map[string]string{
		"postgres": `SELECT COUNT(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()`,
		"mysql":    `SELECT COUNT(*) FROM information_schema.innodb_trx WHERE trx_state = 'LOCK WAIT'`,
	}

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			dsn := os.Getenv(b.envVar)
			if dsn == "" {
				t.Skipf("set %s to run the %s integration tests", b.envVar, b.name)
			}
			// The cache asked for by name: on Postgres the ORM keeps none
			// unless it is, pgx caching statements itself.
			db, err := Connect(dbconfig.Connection{Driver: b.name, URL: dsn, MaxOpenConns: 4},
				orm.WithStatementCache(stmtcache.DefaultSize))
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			for _, statement := range ddl[b.family()] {
				if _, err := db.Exec(ctx, statement); err != nil {
					t.Fatalf("%v\nSQL: %s", err, statement)
				}
			}
			t.Cleanup(func() {
				_, _ = db.Exec(context.Background(), "DROP TABLE IF EXISTS orm_stmtcache_lock_rows")
				_ = db.Close()
			})
			if db.StatementCache() == nil {
				t.Fatalf("the statement cache is off for %s; the test would exercise nothing", b.envVar)
			}
			if _, err := db.Exec(ctx, "INSERT INTO orm_stmtcache_lock_rows (id, n) VALUES (1, 0)"); err != nil {
				t.Fatal(err)
			}
			row := func(q *orm.Query[StmtLockRow]) *orm.Query[StmtLockRow] { return q.Where(orm.Eq("id", 1)) }

			// The read is cached on its second run.
			for range 2 {
				if _, err := row(db.Model[StmtLockRow]()).First(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if db.StatementCache().Len() == 0 {
				t.Fatal("nothing was cached; the test would exercise nothing")
			}

			// The second transaction runs the cached read, so the statement
			// is prepared on its connection too.
			second, err := db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = second.Rollback() })
			if _, err := second.Exec(ctx, shortLockWait[b.family()]); err != nil {
				t.Fatal(err)
			}
			if _, err := row(second.Model[StmtLockRow]()).First(ctx); err != nil {
				t.Fatal(err)
			}

			first, err := db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = first.Rollback() })
			if _, err := row(first.Model[StmtLockRow]()).ForUpdate().First(ctx); err != nil {
				t.Fatal(err)
			}

			// The second queues for the row the first holds.
			queued := make(chan error, 1)
			go func() {
				locked, err := row(second.Model[StmtLockRow]()).ForUpdate().First(ctx)
				if err == nil && locked.N != 1 {
					t.Errorf("the second transaction read n = %d, want the first's committed 1", locked.N)
				}
				if err == nil {
					err = second.Commit()
				}
				queued <- err
			}()
			deadline := time.Now().Add(lockTimeout / 2)
			for {
				var waiting int
				if err := db.SQLDB().QueryRowContext(ctx, lockWaiters[b.family()]).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the second transaction never queued for the row")
				}
				time.Sleep(20 * time.Millisecond)
			}

			// A migration elsewhere changes the schema; the first's next
			// cached read drops every statement — one prepared on the
			// connection the second is waiting on.
			stmtcache.SchemaChanged()
			started := time.Now()
			if _, err := row(first.Model[StmtLockRow]()).First(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := first.Exec(ctx, "UPDATE orm_stmtcache_lock_rows SET n = n + 1 WHERE id = 1"); err != nil {
				t.Fatal(err)
			}
			if err := first.Commit(); err != nil {
				t.Fatal(err)
			}
			if waited := time.Since(started); waited > lockTimeout/2 {
				t.Errorf("the first transaction's read took %v: it waited on the connection of the transaction queued behind it", waited.Round(time.Millisecond))
			}
			select {
			case err := <-queued:
				if err != nil {
					t.Fatalf("the transaction queued for the row failed: %v", err)
				}
			case <-time.After(2 * lockTimeout):
				t.Fatal("the transaction queued for the row never finished")
			}
		})
	}
}
