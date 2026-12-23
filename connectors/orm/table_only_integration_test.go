package ormconnector

import (
	"context"
	"strings"
	"testing"

	"lemmego.org/orm"
)

// A table-only query — Model[struct{}]().Table(name) — counts, checks,
// updates and deletes rows without a struct to hold them, on each server;
// a Limit on PostgreSQL addresses rows by (tableoid, ctid), and on MySQL
// natively.
func TestIntegrationTableOnlyQueries(t *testing.T) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			db := openLockBackend(t, b) // jobs 1, 2, 3
			for n := 4; n <= 7; n++ {
				if _, err := db.Model[LockJob]().Create(ctx, &LockJob{Status: "queued", N: n}); err != nil {
					t.Fatal(err)
				}
			}
			jobs := func() *orm.Query[struct{}] { return db.Model[struct{}]().Table("orm_lock_jobs") }
			left := func(t *testing.T) []int {
				t.Helper()
				ns, err := jobs().OrderBy(orm.Asc("n")).Pluck[int](ctx, "n")
				if err != nil {
					t.Fatal(err)
				}
				return ns
			}

			if n, err := jobs().Where(orm.Gte("n", 5)).Count(ctx); err != nil || n != 3 {
				t.Fatalf("Count = %d, %v", n, err)
			}
			if found, err := jobs().Where(orm.Eq("n", 7)).Exists(ctx); err != nil || !found {
				t.Fatalf("Exists = %v, %v", found, err)
			}

			if _, err := jobs().Where(orm.Lte("n", 2)).UpdateAll(ctx, map[string]any{"status": "done"}); err != nil {
				t.Fatal(err)
			}
			if n, _ := jobs().Where(orm.Eq("status", "done")).Count(ctx); n != 2 {
				t.Fatalf("UpdateAll marked %d done, want 2", n)
			}
			if _, err := jobs().Where(orm.Eq("status", "done")).DeleteAll(ctx); err != nil {
				t.Fatal(err)
			}
			if got := left(t); len(got) != 5 || got[0] != 3 {
				t.Fatalf("after DeleteAll: %v, want [3 4 5 6 7]", got)
			}

			// The first one in the query's order, and no other.
			if _, err := jobs().Where(orm.Gte("n", 0)).OrderBy(orm.Desc("n")).Limit(1).DeleteAll(ctx); err != nil {
				t.Fatalf("a limited delete: %v", err)
			}
			if got := left(t); len(got) != 4 || got[3] != 6 {
				t.Fatalf("after a limited delete: %v, want [3 4 5 6]", got)
			}
			deleted, err := jobs().Where(orm.Gte("n", 4)).OrderBy(orm.Asc("n")).DeleteInBatches(ctx, 2)
			if err != nil || deleted != 3 {
				t.Fatalf("DeleteInBatches = %d, %v; want 3", deleted, err)
			}
			if got := left(t); len(got) != 1 || got[0] != 3 {
				t.Fatalf("after DeleteInBatches: %v, want [3]", got)
			}

			if _, err := jobs().All(ctx); err == nil || !strings.Contains(err.Error(), "has no mappable fields") {
				t.Fatalf("All on a table-only query = %v, want the no-fields error", err)
			}
		})
	}
}

// A ctid is unique only within one table, and a partitioned table is
// several: the first row of each partition is (0,1). A Limit that addressed
// rows by ctid alone deleted one row from every partition.
func TestIntegrationTableOnlyLimitOnAPartitionedTable(t *testing.T) {
	var b backend
	for _, candidate := range backends {
		if candidate.name == "postgres" {
			b = candidate
		}
	}
	db := openBackend(t, b)
	ctx := context.Background()
	for _, statement := range []string{
		`DROP TABLE IF EXISTS orm_parted`,
		`CREATE TABLE orm_parted (n INTEGER NOT NULL) PARTITION BY RANGE (n)`,
		`CREATE TABLE orm_parted_low PARTITION OF orm_parted FOR VALUES FROM (0) TO (10)`,
		`CREATE TABLE orm_parted_high PARTITION OF orm_parted FOR VALUES FROM (10) TO (20)`,
		`INSERT INTO orm_parted (n) VALUES (1), (2), (11), (12)`,
	} {
		if _, err := db.Exec(ctx, statement); err != nil {
			t.Fatalf("%v\nSQL: %s", err, statement)
		}
	}
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DROP TABLE IF EXISTS orm_parted`) })

	parted := db.Model[struct{}]().Table("orm_parted")
	if _, err := parted.Where(orm.Gte("n", 0)).OrderBy(orm.Asc("n")).Limit(1).DeleteAll(ctx); err != nil {
		t.Fatal(err)
	}
	ns, err := parted.OrderBy(orm.Asc("n")).Pluck[int](ctx, "n")
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 3 || ns[0] != 2 || ns[1] != 11 {
		t.Fatalf("left %v, want [2 11 12]", ns)
	}
}
