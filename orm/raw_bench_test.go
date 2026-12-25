package orm_test

import (
	"context"
	"testing"

	"lemmego.org/orm"
)

// The hand-written SQL paths: a query with a RawPredicate and a
// RawOrdering rendered for PostgreSQL and MySQL (no database), and Exec on
// SQLite. They use only API older than the placeholder rewrite, so the same
// file runs against an earlier release for benchstat.

func benchmarkBuildRaw(b *testing.B, dialect orm.Dialect) {
	db := orm.Open(nil, dialect)
	b.ReportAllocs()
	for b.Loop() {
		query, _ := db.Model[benchItem]().
			Where(orm.Eq("price", 10), orm.RawPredicate("(lower(name) = ? OR note IS NULL)", "a")).
			OrderBy(orm.RawOrdering("(id = ?) DESC", 3)).Limit(20).SQL()
		if query == "" {
			b.Fatal("no SQL")
		}
	}
}

func BenchmarkBuildRawPostgres(b *testing.B) { benchmarkBuildRaw(b, orm.Postgres()) }
func BenchmarkBuildRawMySQL(b *testing.B)    { benchmarkBuildRaw(b, orm.MySQL()) }

func BenchmarkWriteExecRaw(b *testing.B) {
	db, ctx := openBenchDB(b), context.Background()
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		if _, err := db.Exec(ctx, `UPDATE bench_items SET price = ? WHERE id = ?`, i, int64(i%benchRows+1)); err != nil {
			b.Fatal(err)
		}
	}
}
