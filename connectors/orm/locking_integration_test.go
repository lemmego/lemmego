package ormconnector

import (
	"context"
	"errors"
	"os"
	"sort"
	"testing"
	"time"

	"lemmego.org/db/dbconfig"
	"lemmego.org/orm"
)

// LockJob and LockNote have tables of their own, so the locking tests never
// share rows with TestIntegration's members.
type LockJob struct {
	ID     int `orm:"primaryKey;autoIncrement"`
	Status string
	N      int
}

func (LockJob) TableName() string { return "orm_lock_jobs" }

type LockNote struct {
	ID    int `orm:"primaryKey;autoIncrement"`
	JobID int
	Body  string
}

func (LockNote) TableName() string { return "orm_lock_notes" }

var lockDDL = map[string][]string{
	"postgres": {
		`DROP TABLE IF EXISTS orm_lock_notes`,
		`DROP TABLE IF EXISTS orm_lock_jobs`,
		`CREATE TABLE orm_lock_jobs (id SERIAL PRIMARY KEY, status TEXT NOT NULL, n INTEGER NOT NULL)`,
		`CREATE TABLE orm_lock_notes (id SERIAL PRIMARY KEY, job_id INTEGER NOT NULL, body TEXT NOT NULL)`,
	},
	"mysql": {
		`DROP TABLE IF EXISTS orm_lock_notes`,
		`DROP TABLE IF EXISTS orm_lock_jobs`,
		`CREATE TABLE orm_lock_jobs (id INT AUTO_INCREMENT PRIMARY KEY, status VARCHAR(32) NOT NULL, n INT NOT NULL) ENGINE=InnoDB`,
		`CREATE TABLE orm_lock_notes (id INT AUTO_INCREMENT PRIMARY KEY, job_id INT NOT NULL, body VARCHAR(255) NOT NULL) ENGINE=InnoDB`,
	},
}

// openLockBackend gives each test a fresh orm_lock_jobs holding jobs 1, 2
// and 3, and a note on job 1.
func openLockBackend(t *testing.T, b backend) *orm.DB {
	t.Helper()
	dsn := os.Getenv(b.envVar)
	if dsn == "" {
		t.Skipf("set %s to run the %s integration tests", b.envVar, b.name)
	}
	db, err := Connect(dbconfig.Connection{Driver: b.name, URL: dsn, MaxOpenConns: 6})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, statement := range lockDDL[b.family()] {
		if _, err := db.Exec(ctx, statement); err != nil {
			t.Fatalf("%s: %v\nSQL: %s", b.name, err, statement)
		}
	}
	t.Cleanup(func() {
		for _, table := range []string{"orm_lock_notes", "orm_lock_jobs"} {
			_, _ = db.Exec(context.Background(), "DROP TABLE IF EXISTS "+table)
		}
		db.Close()
	})
	for i, status := range []string{"queued", "queued", "queued"} {
		if _, err := db.Model[LockJob]().Create(ctx, &LockJob{Status: status, N: i + 1}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Model[LockNote]().Create(ctx, &LockNote{JobID: 1, Body: "first"}); err != nil {
		t.Fatal(err)
	}
	return db
}

// holding begins a transaction that has locked job 1 with lock, and rolls it
// back when the test ends.
func holding(t *testing.T, db *orm.DB, lock func(*orm.Query[LockJob]) *orm.Query[LockJob]) *orm.Tx {
	t.Helper()
	tx, err := db.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	if _, err := lock(tx.Model[LockJob]().Where(orm.Eq("id", 1))).First(context.Background()); err != nil {
		t.Fatal(err)
	}
	return tx
}

func begin(t *testing.T, db *orm.DB) *orm.Tx {
	t.Helper()
	tx, err := db.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

func TestIntegrationRowLocks(t *testing.T) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()

			t.Run("ForUpdateMakesTheNextLockerWait", func(t *testing.T) {
				db := openLockBackend(t, b)
				first := holding(t, db, (*orm.Query[LockJob]).ForUpdate)

				done := make(chan error, 1)
				second := begin(t, db)
				go func() {
					_, err := second.Model[LockJob]().Where(orm.Eq("id", 1)).ForUpdate().First(ctx)
					done <- err
				}()
				select {
				case err := <-done:
					t.Fatalf("the second FOR UPDATE did not wait for the first: %v", err)
				case <-time.After(400 * time.Millisecond):
				}
				if err := first.Rollback(); err != nil {
					t.Fatal(err)
				}
				select {
				case err := <-done:
					if err != nil {
						t.Fatalf("the second FOR UPDATE failed once the first ended: %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("the second FOR UPDATE was still waiting after the first ended")
				}
			})

			t.Run("NoWaitFailsAtOnce", func(t *testing.T) {
				db := openLockBackend(t, b)
				holding(t, db, (*orm.Query[LockJob]).ForUpdate)

				started := time.Now()
				_, err := begin(t, db).Model[LockJob]().Where(orm.Eq("id", 1)).ForUpdate().NoWait().First(ctx)
				if err == nil {
					t.Fatal("NOWAIT read a row another transaction holds")
				}
				if waited := time.Since(started); waited > 2*time.Second {
					t.Fatalf("NOWAIT waited %s", waited)
				}
			})

			t.Run("SkipLockedLeavesHeldRowsOut", func(t *testing.T) {
				db := openLockBackend(t, b)
				holding(t, db, (*orm.Query[LockJob]).ForUpdate)

				jobs, err := begin(t, db).Model[LockJob]().OrderBy(orm.Asc("id")).ForUpdate().SkipLocked().All(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if ids := lockJobIDs(jobs); len(ids) != 2 || ids[0] != 2 || ids[1] != 3 {
					t.Fatalf("SKIP LOCKED returned jobs %v, want [2 3]", ids)
				}
			})

			t.Run("ForShareAdmitsSharersAndHoldsOffWriters", func(t *testing.T) {
				db := openLockBackend(t, b)
				holding(t, db, (*orm.Query[LockJob]).ForShare)

				if _, err := begin(t, db).Model[LockJob]().Where(orm.Eq("id", 1)).ForShare().NoWait().First(ctx); err != nil {
					t.Fatalf("a second shared lock was refused: %v", err)
				}
				if _, err := begin(t, db).Model[LockJob]().Where(orm.Eq("id", 1)).ForUpdate().NoWait().First(ctx); err == nil {
					t.Fatal("FOR UPDATE took a row another transaction holds FOR SHARE")
				}
			})

			t.Run("ACountHoldsTheRowsItCounted", func(t *testing.T) {
				db := openLockBackend(t, b)
				counter := begin(t, db)
				counted, err := counter.Model[LockJob]().Where(orm.Eq("status", "queued"), orm.Lte("n", 2)).ForUpdate().Count(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if counted != 2 {
					t.Fatalf("counted %d, want 2", counted)
				}
				for _, id := range []int{1, 2} {
					_, err := begin(t, db).Model[LockJob]().Where(orm.Eq("id", id)).ForUpdate().NoWait().First(ctx)
					if err == nil {
						t.Errorf("job %d was free, though a locking count read it", id)
					}
				}

				sum, err := counter.Model[LockJob]().Where(orm.Eq("id", 3)).ForUpdate().Sum[int64](ctx, "n")
				if err != nil || sum != 3 {
					t.Fatalf("Sum under a lock = %d, %v; want 3", sum, err)
				}
				if _, err := begin(t, db).Model[LockJob]().Where(orm.Eq("id", 3)).ForUpdate().NoWait().First(ctx); err == nil {
					t.Error("job 3 was free, though a locking sum read it")
				}
				if exists, err := counter.Model[LockJob]().Where(orm.Eq("id", 2)).ForUpdate().Exists(ctx); err != nil || !exists {
					t.Fatalf("Exists under a lock = %v, %v", exists, err)
				}
			})

			t.Run("ForUpdateOfLocksOnlyTheNamedTable", func(t *testing.T) {
				db := openLockBackend(t, b)
				type jobWithNote struct {
					ID   int
					Body *string
				}
				locker := begin(t, db)
				rows, err := locker.Model[LockJob]().
					LeftJoin[LockNote](orm.ColEq("orm_lock_notes.job_id", "orm_lock_jobs.id")).
					Where(orm.Eq("orm_lock_jobs.id", 1)).
					Select("orm_lock_jobs.id", "orm_lock_notes.body").
					ForUpdateOf("orm_lock_jobs").
					As[jobWithNote]().All(ctx)
				if b.name == "mariadb" {
					// MariaDB has no FOR UPDATE OF, and a lock on every
					// joined table is not what was asked for.
					if !errors.Is(err, orm.ErrUnsupported) {
						t.Fatalf("got %v, want ErrUnsupported", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if len(rows) != 1 || rows[0].Body == nil || *rows[0].Body != "first" {
					t.Fatalf("got %+v", rows)
				}
				if _, err := begin(t, db).Model[LockJob]().Where(orm.Eq("id", 1)).ForUpdate().NoWait().First(ctx); err == nil {
					t.Fatal("the job was free, though the join locked it")
				}
				if _, err := begin(t, db).Model[LockNote]().Where(orm.Eq("job_id", 1)).ForUpdate().NoWait().First(ctx); err != nil {
					t.Fatalf("the note was locked, though only orm_lock_jobs was named: %v", err)
				}
			})

			t.Run("OutsideATransactionIsRefused", func(t *testing.T) {
				db := openLockBackend(t, b)
				if _, err := db.Model[LockJob]().ForUpdate().All(ctx); !errors.Is(err, orm.ErrLockOutsideTransaction) {
					t.Fatalf("got %v, want ErrLockOutsideTransaction", err)
				}
			})
		})
	}
}

func lockJobIDs(jobs []LockJob) []int {
	ids := make([]int, len(jobs))
	for i, job := range jobs {
		ids[i] = job.ID
	}
	sort.Ints(ids)
	return ids
}
