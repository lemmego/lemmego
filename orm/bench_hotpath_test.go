// Benchmarks for the ORM's read path: one row by key, a page of 20 and of
// 100 rows, and a hand-written query.
//
// They run against an in-process SQLite database, so CI can run them and
// nothing about a network is being measured: what is left is what the ORM
// itself costs per call — building the SQL, preparing the statement, and
// scanning rows into structs. The model has a timestamp and a nullable
// column because real ones do, and both take the scanner's slower paths.
//
// Run them before and after anything that touches the read path:
//
//	go test -run XXX -bench BenchmarkRead -benchmem -count 6 . | tee new.txt
//
// and compare with benchstat. They use only API that predates the statement
// cache and the scan plan, so the same file runs against an older release.

package orm_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"lemmego.org/orm"
)

type benchItem struct {
	ID        int64 `orm:"primaryKey;autoIncrement"`
	Name      string
	Price     int
	Note      string // NULL in every other row
	CreatedAt time.Time
}

func (benchItem) TableName() string { return "bench_items" }

const benchRows = 1000

func openBenchDB(b *testing.B) *orm.DB {
	b.Helper()
	sqlDB, err := sql.Open("sqlite3", fmt.Sprintf("file:%s/bench.db?_journal_mode=WAL", b.TempDir()))
	if err != nil {
		b.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	b.Cleanup(func() { sqlDB.Close() })
	if _, err := sqlDB.Exec(`CREATE TABLE bench_items (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		price INTEGER NOT NULL,
		note TEXT,
		created_at DATETIME NOT NULL)`); err != nil {
		b.Fatal(err)
	}
	tx, err := sqlDB.Begin()
	if err != nil {
		b.Fatal(err)
	}
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := 1; i <= benchRows; i++ {
		var note any
		if i%2 == 0 {
			note = fmt.Sprintf("note %d", i)
		}
		if _, err := tx.Exec(`INSERT INTO bench_items (name, price, note, created_at) VALUES (?, ?, ?, ?)`,
			fmt.Sprintf("Item %d", i), (i*37)%10000, note, created); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	return orm.Open(sqlDB, orm.SQLite())
}

func BenchmarkReadFind(b *testing.B) {
	db, ctx := openBenchDB(b), context.Background()
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		item, err := db.Model[benchItem]().Find(ctx, int64(i%benchRows+1))
		if err != nil || item.ID == 0 {
			b.Fatal(item, err)
		}
	}
}

func BenchmarkReadFirstWhere(b *testing.B) {
	db, ctx := openBenchDB(b), context.Background()
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		item, err := db.Model[benchItem]().Where(orm.Eq("name", fmt.Sprintf("Item %d", i%benchRows+1))).First(ctx)
		if err != nil || item.ID == 0 {
			b.Fatal(item, err)
		}
	}
}

func benchmarkGet(b *testing.B, n int) {
	db, ctx := openBenchDB(b), context.Background()
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		items, err := db.Model[benchItem]().OrderBy(orm.Asc("id")).Limit(n).Offset(i % (benchRows - n)).All(ctx)
		if err != nil || len(items) != n {
			b.Fatal(len(items), err)
		}
	}
}

func BenchmarkReadGet20(b *testing.B)  { benchmarkGet(b, 20) }
func BenchmarkReadGet100(b *testing.B) { benchmarkGet(b, 100) }

func BenchmarkReadRaw(b *testing.B) {
	db, ctx := openBenchDB(b), context.Background()
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		item, err := db.Raw[benchItem](`SELECT id, name, price, note, created_at FROM bench_items WHERE id = ?`, int64(i%benchRows+1)).First(ctx)
		if err != nil || item.ID == 0 {
			b.Fatal(item, err)
		}
	}
}

func BenchmarkReadRawGet100(b *testing.B) {
	db, ctx := openBenchDB(b), context.Background()
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		items, err := db.Raw[benchItem](`SELECT id, name, price, note, created_at FROM bench_items ORDER BY id LIMIT 100 OFFSET ?`, i%(benchRows-100)).All(ctx)
		if err != nil || len(items) != 100 {
			b.Fatal(len(items), err)
		}
	}
}

// BenchmarkTxReadFind and BenchmarkTxExecRaw run inside one transaction,
// through the context as a request switched with orm.UseTx does: the cost a
// transaction adds per statement — its guard against a second statement
// started while one runs (ErrConcurrentTx) — shows against BenchmarkReadFind
// and BenchmarkWriteExecRaw.
func BenchmarkTxReadFind(b *testing.B) {
	db := openBenchDB(b)
	tx, err := db.Begin(context.Background())
	if err != nil {
		b.Fatal(err)
	}
	defer tx.Rollback()
	ctx := orm.WithTx(context.Background(), tx)
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		item, err := orm.Model[benchItem]().Find(ctx, int64(i%benchRows+1))
		if err != nil || item.ID == 0 {
			b.Fatal(item, err)
		}
	}
}

func BenchmarkTxExecRaw(b *testing.B) {
	db := openBenchDB(b)
	tx, err := db.Begin(context.Background())
	if err != nil {
		b.Fatal(err)
	}
	defer tx.Rollback()
	ctx := orm.WithTx(context.Background(), tx)
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		if _, err := orm.Exec(ctx, "UPDATE bench_items SET price = ? WHERE id = ?", i, i%benchRows+1); err != nil {
			b.Fatal(err)
		}
	}
}
