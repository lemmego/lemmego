package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// The scan plan replaces per-row mapping, so these tests pin what per-row
// mapping did, across rows: a plan reuses its destinations from one row to
// the next, and a value left over from the row before is the failure each
// of them is looking for.

type planStatus string

type planAudit struct {
	CreatedBy string
	Revision  int
}

type planRow struct {
	ID        int64 `orm:"primaryKey;autoIncrement"`
	Name      string
	Count     int
	Big       int64
	Flag      bool
	Ratio     float64
	Blob      []byte
	Status    planStatus
	Nick      *string
	Score     *int
	Label     sql.NullString
	Stamp     time.Time
	StampPtr  *time.Time
	StampNull sql.NullTime
	planAudit
}

func (planRow) TableName() string { return "plan_rows" }

func openPlanDB(t *testing.T) *DB { return openPlanDBAt(t, ":memory:", 1) }

// openPlanDBAt opens the fixture at dsn with a pool of conns connections; a
// pool larger than one needs a file, since each connection to :memory: has a
// database of its own.
func openPlanDBAt(t *testing.T, dsn string, conns int) *DB {
	t.Helper()
	sqlDB, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(conns)
	t.Cleanup(func() { sqlDB.Close() })
	// stamp columns are TEXT, so SQLite hands them back as strings and the
	// time scanner has to parse them.
	if _, err := sqlDB.Exec(`CREATE TABLE plan_rows (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT, count INTEGER, big INTEGER, flag BOOLEAN, ratio REAL, blob BLOB,
		status TEXT, nick TEXT, score INTEGER, label TEXT,
		stamp TEXT, stamp_ptr TEXT, stamp_null TEXT,
		created_by TEXT, revision INTEGER)`); err != nil {
		t.Fatal(err)
	}
	// Row 1 has every column set; row 2 has every column NULL; row 3 is
	// set again with other values.
	if _, err := sqlDB.Exec(`INSERT INTO plan_rows VALUES
		(1, 'one', 11, 111, 1, 1.5, X'01', 'active', 'n1', 7, 'l1', '2026-01-02 03:04:05', '2026-01-02 03:04:05', '2026-01-02 03:04:05', 'ada', 3),
		(2, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL),
		(3, 'three', 33, 333, 0, 3.5, X'03', 'gone', 'n3', 9, 'l3', '2027-05-06T07:08:09Z', '2027-05-06T07:08:09Z', '2027-05-06T07:08:09Z', 'bob', 4)`); err != nil {
		t.Fatal(err)
	}
	return Open(sqlDB, SQLite())
}

func TestAPlanCarriesEachRowsOwnValuesAndLeavesNullsZero(t *testing.T) {
	db, ctx := openPlanDB(t), context.Background()
	check := func(t *testing.T, rows []planRow) {
		t.Helper()
		if len(rows) != 3 {
			t.Fatalf("read %d rows", len(rows))
		}
		first, null, third := rows[0], rows[1], rows[2]
		stamp1 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		stamp3 := time.Date(2027, 5, 6, 7, 8, 9, 0, time.UTC)

		if first.Name != "one" || first.Count != 11 || first.Big != 111 || !first.Flag || first.Ratio != 1.5 ||
			string(first.Blob) != "\x01" || first.Status != "active" || first.Label != (sql.NullString{String: "l1", Valid: true}) ||
			first.CreatedBy != "ada" || first.Revision != 3 {
			t.Errorf("row 1 = %+v", first)
		}
		if first.Nick == nil || *first.Nick != "n1" || first.Score == nil || *first.Score != 7 {
			t.Errorf("row 1 pointers = %v %v", first.Nick, first.Score)
		}
		if !first.Stamp.Equal(stamp1) || first.StampPtr == nil || !first.StampPtr.Equal(stamp1) ||
			!first.StampNull.Valid || !first.StampNull.Time.Equal(stamp1) {
			t.Errorf("row 1 times = %v %v %v", first.Stamp, first.StampPtr, first.StampNull)
		}

		if !reflect.DeepEqual(null, planRow{ID: 2}) {
			t.Errorf("a row of NULLs is not the zero value:\n%+v", null)
		}

		if third.Name != "three" || third.Count != 33 || third.Big != 333 || third.Flag || third.Ratio != 3.5 ||
			string(third.Blob) != "\x03" || third.Status != "gone" || third.Label.String != "l3" ||
			third.CreatedBy != "bob" || third.Revision != 4 {
			t.Errorf("row 3 = %+v", third)
		}
		if third.Nick == nil || *third.Nick != "n3" || third.Score == nil || *third.Score != 9 {
			t.Errorf("row 3 pointers = %v %v", third.Nick, third.Score)
		}
		if first.Nick == third.Nick || first.StampPtr == third.StampPtr {
			t.Error("two rows share one pointer")
		}
		if !third.Stamp.Equal(stamp3) || !third.StampPtr.Equal(stamp3) || !third.StampNull.Time.Equal(stamp3) {
			t.Errorf("row 3 times = %v %v %v", third.Stamp, third.StampPtr, third.StampNull)
		}
		if &first.Blob[0] == &third.Blob[0] {
			t.Error("two rows share one byte slice")
		}
	}

	t.Run("a model", func(t *testing.T) {
		rows, err := db.Model[planRow]().OrderBy(Asc("id")).All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		check(t, rows)
	})
	t.Run("a raw query", func(t *testing.T) {
		rows, err := db.Raw[planRow](`SELECT *, 'extra' AS unmapped FROM plan_rows WHERE id > ? ORDER BY id`, 0).All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		check(t, rows)
	})
	t.Run("the reflect.Type path relations use", func(t *testing.T) {
		info, err := ModelInfoFor[planRow]()
		if err != nil {
			t.Fatal(err)
		}
		result, err := db.SQLDB().Query(`SELECT * FROM plan_rows ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer result.Close()
		value, err := scanRowsInto(result, info)
		if err != nil {
			t.Fatal(err)
		}
		check(t, value.Interface().([]planRow))
	})
}

// The conversions are database/sql's own, failures included: a defined type
// takes only what database/sql converts into it by reflection, and a bad
// number fails with database/sql's message.
func TestAPlanConvertsAsDatabaseSQLDoes(t *testing.T) {
	db, ctx := openPlanDB(t), context.Background()

	type asText struct{ Name string }
	got, err := db.Raw[asText](`SELECT count AS name FROM plan_rows WHERE id = ?`, 1).First(ctx)
	if err != nil || got.Name != "11" {
		t.Fatalf("an integer into a string field: %+v, %v", got, err)
	}

	type asStatus struct{ Status planStatus }
	_, err = db.Raw[asStatus](`SELECT count AS status FROM plan_rows WHERE id = ?`, 1).First(ctx)
	if err == nil || !strings.Contains(err.Error(), "unsupported Scan, storing driver.Value type int64 into type *orm.planStatus") {
		t.Fatalf("an integer into a defined string type: %v", err)
	}

	type asCount struct{ Count int }
	_, err = db.Raw[asCount](`SELECT name AS count FROM plan_rows WHERE id = ?`, 1).First(ctx)
	if err == nil || !strings.Contains(err.Error(), `converting driver.Value type string ("one") to a int: invalid syntax`) {
		t.Fatalf("text into an int field: %v", err)
	}

	type asInt struct{ Count int }
	counts, err := db.Raw[asInt](`SELECT count FROM plan_rows WHERE id IN (?, ?) ORDER BY id`, 1, 3).All(ctx)
	if err != nil || len(counts) != 2 || counts[0].Count != 11 || counts[1].Count != 33 {
		t.Fatalf("ints: %+v, %v", counts, err)
	}
}

func TestStrictMappingFailsOnTheFirstRowAndNotOnAnEmptyResult(t *testing.T) {
	db, ctx := openPlanDB(t), context.Background()
	type narrow struct{ Name string }

	rows, err := db.SQLDB().Query(`SELECT name, count FROM plan_rows WHERE id = 1`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = scanRows[narrow](rows, true)
	rows.Close()
	var mapping *MappingError
	if !errors.As(err, &mapping) || mapping.Column != "count" {
		t.Fatalf("strict mapping of an unknown column: %v", err)
	}

	rows, err = db.SQLDB().Query(`SELECT name, count FROM plan_rows WHERE id = 0`)
	if err != nil {
		t.Fatal(err)
	}
	values, err := scanRows[narrow](rows, true)
	rows.Close()
	if err != nil || len(values) != 0 {
		t.Fatalf("an empty result under strict mapping: %v, %v", values, err)
	}

	values2, err := db.Raw[narrow](`SELECT name, count FROM plan_rows WHERE id = ?`, 1).All(ctx)
	if err != nil || len(values2) != 1 || values2[0].Name != "one" {
		t.Fatalf("non-strict mapping discards the column: %v, %v", values2, err)
	}
}

// One type read with different column lists gets a plan per list.
func TestAPlanIsPerColumnList(t *testing.T) {
	db, ctx := openPlanDB(t), context.Background()
	for range 3 {
		narrow, err := db.Model[planRow]().Select("id", "name").Where(Eq("id", 3)).First(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if narrow.Name != "three" || narrow.Count != 0 {
			t.Fatalf("Select(id, name) read %+v", narrow)
		}
		swapped, err := db.Model[planRow]().Select("name", "id").Where(Eq("id", 3)).First(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if swapped.Name != "three" || swapped.ID != 3 {
			t.Fatalf("Select(name, id) read %+v", swapped)
		}
		full, err := db.Model[planRow]().Find(ctx, int64(3))
		if err != nil {
			t.Fatal(err)
		}
		if full.Count != 33 || full.Name != "three" {
			t.Fatalf("the full read %+v", full)
		}
	}
	info, err := ModelInfoFor[planRow]()
	if err != nil {
		t.Fatal(err)
	}
	a := planFor(info, []string{"id", "name"})
	if planFor(info, []string{"id", "name"}) != a {
		t.Fatal("the same column list was planned twice")
	}
	if planFor(info, []string{"name", "id"}) == a {
		t.Fatal("two column lists share a plan")
	}
}

// A projection that varies per query cannot grow the plans without bound,
// and is still read correctly past the bound.
func TestPlansPerTypeAreBounded(t *testing.T) {
	type bounded struct{ A, B int }
	info, err := ModelInfoFor[bounded]()
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxPlansPerType + 10 {
		plan := planFor(info, []string{"a", fmt.Sprintf("x%d", i)})
		if plan.firstUnknown != 1 {
			t.Fatalf("plan %d: firstUnknown = %d", i, plan.firstUnknown)
		}
	}
	loaded, _ := scanPlans.Load(info.Type)
	if n := len(*loaded.(*planSet).plans.Load()); n != maxPlansPerType {
		t.Fatalf("%d plans kept for one type, want %d", n, maxPlansPerType)
	}
}

// A path through an embedded pointer is allocated as a row is read, as
// fieldByIndex always did.
type PlanInner struct{ Note string }
type planOuter struct {
	ID int64
	*PlanInner
}

func TestAPathThroughAPointerIsAllocatedPerRow(t *testing.T) {
	typ := reflect.TypeFor[planOuter]()
	note := FieldInfo{Name: "Note", Column: "note", Index: []int{1, 0}, Type: reflect.TypeFor[string]()}
	id := FieldInfo{Name: "ID", Column: "id", Index: []int{0}, Type: reflect.TypeFor[int64]()}
	info := &ModelInfo{Type: typ, ByColumn: map[string]FieldInfo{"id": id, "note": note}}

	plan := buildPlan(info, []string{"id", "note"})
	if !plan.slots[1].viaPointer || plan.slots[0].viaPointer {
		t.Fatalf("viaPointer = %v, %v", plan.slots[0].viaPointer, plan.slots[1].viaPointer)
	}
	scanner := plan.scanner()
	rows := make([]planOuter, 2)
	for i := range rows {
		if err := scanner.point(reflect.ValueOf(&rows[i]).Elem(), info); err != nil {
			t.Fatal(err)
		}
		if err := scanner.dest[0].(sql.Scanner).Scan(int64(i + 1)); err != nil {
			t.Fatal(err)
		}
		if err := scanner.dest[1].(sql.Scanner).Scan(fmt.Sprintf("note %d", i+1)); err != nil {
			t.Fatal(err)
		}
	}
	if rows[0].PlanInner == nil || rows[1].PlanInner == nil || rows[0].PlanInner == rows[1].PlanInner {
		t.Fatalf("embedded pointers %p %p", rows[0].PlanInner, rows[1].PlanInner)
	}
	if rows[0].Note != "note 1" || rows[1].Note != "note 2" || rows[1].ID != 2 {
		t.Fatalf("rows %+v %+v", rows[0], *rows[1].PlanInner)
	}
}

// keepScanner sets itself only for a value, as a hand-written Scanner may.
type keepScanner struct{ value string }

func (k *keepScanner) Scan(src any) error {
	if src != nil {
		k.value = fmt.Sprint(src)
	}
	return nil
}

// A single-column result reuses one value for every row; each row must
// still start from zero, as a freshly allocated one did.
func TestScalarRowsStartFromZero(t *testing.T) {
	db, ctx := openPlanDB(t), context.Background()

	names, err := db.Model[planRow]().OrderBy(Asc("id")).Pluck[string](ctx, "name")
	if err != nil || !reflect.DeepEqual(names, []string{"one", "", "three"}) {
		t.Fatalf("Pluck[string] = %q, %v", names, err)
	}
	nicks, err := db.Model[planRow]().OrderBy(Asc("id")).Pluck[*string](ctx, "nick")
	if err != nil || len(nicks) != 3 || *nicks[0] != "n1" || nicks[1] != nil || *nicks[2] != "n3" || nicks[0] == nicks[2] {
		t.Fatalf("Pluck[*string] = %v, %v", nicks, err)
	}
	kept, err := db.Model[planRow]().OrderBy(Asc("id")).Pluck[keepScanner](ctx, "name")
	if err != nil || len(kept) != 3 || kept[0].value != "one" || kept[1].value != "" || kept[2].value != "three" {
		t.Fatalf("Pluck[keepScanner] = %+v, %v", kept, err)
	}
	stamps, err := db.Model[planRow]().OrderBy(Asc("id")).Pluck[time.Time](ctx, "stamp")
	if err != nil || len(stamps) != 3 || stamps[0].Year() != 2026 || !stamps[1].IsZero() || stamps[2].Year() != 2027 {
		t.Fatalf("Pluck[time.Time] = %v, %v", stamps, err)
	}
	statuses, err := db.Model[planRow]().OrderBy(Asc("id")).Pluck[planStatus](ctx, "status")
	if err != nil || !reflect.DeepEqual(statuses, []planStatus{"active", "", "gone"}) {
		t.Fatalf("Pluck[planStatus] = %q, %v", statuses, err)
	}
	total, err := db.Model[planRow]().Sum[int64](ctx, "count")
	if err != nil || total != 44 {
		t.Fatalf("Sum = %d, %v", total, err)
	}
}

// Plans are shared between goroutines; each result set's destinations are
// its own.
func TestPlansAreSafeToShare(t *testing.T) {
	// Several connections, so result sets are scanned at the same time.
	db, ctx := openPlanDBAt(t, "file:"+t.TempDir()+"/plans.db?_journal_mode=WAL", 8), context.Background()
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for worker := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				id := int64(1 + 2*((worker+i)%2))
				var err error
				if i%2 == 0 {
					var row *planRow
					row, err = db.Model[planRow]().Find(ctx, id)
					if err == nil && row.ID != id {
						err = fmt.Errorf("asked for %d, read %d", id, row.ID)
					}
				} else {
					var row *planRow
					row, err = db.Model[planRow]().Select("name", "id").Where(Eq("id", id)).First(ctx)
					if err == nil && (row.ID != id || row.Count != 0) {
						err = fmt.Errorf("asked for %d, read %+v", id, row)
					}
				}
				if err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}
