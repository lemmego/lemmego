package ormconnector

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"testing"
	"time"

	"lemmego.org/orm"
)

// sdpRow is a projection, not a model: its DeletedAt is a column to read.
type sdpRow struct {
	ID        int
	Name      string
	DeletedAt *time.Time
}

type sdpNullRow struct {
	ID        int
	DeletedAt sql.NullTime
}

func renderSDP(rows []sdpRow) string {
	out := make([]string, len(rows))
	for i, row := range rows {
		deleted := "-"
		if row.DeletedAt != nil {
			deleted = row.DeletedAt.UTC().Format(time.DateOnly)
		}
		out[i] = strconv.Itoa(row.ID) + ":" + deleted
	}
	return strings.Join(out, ",")
}

// A DeletedAt on a projection is read on each database — by Raw, by As and
// through a FromSub, which adds no deleted_at IS NULL of its own to the
// derived table — while the soft-deletable model the same rows come from
// still hides its trashed one, and the model type itself read as a raw row
// or a derived table's shape takes every row with its deleted_at.
func TestIntegrationSoftDeleteProjections(t *testing.T) {
	const all = "1:-,2:2026-01-01"
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			db, ctx := openSDJBackend(t, b), context.Background()

			raw, err := db.Raw[sdpRow](`SELECT id, name, deleted_at FROM orm_sdj_authors ORDER BY id`).All(ctx)
			if err != nil || renderSDP(raw) != all {
				t.Errorf("Raw = %s, %v; want %s", renderSDP(raw), err, all)
			}
			nulls, err := db.Raw[sdpNullRow](`SELECT id, deleted_at FROM orm_sdj_authors ORDER BY id`).All(ctx)
			if err != nil || len(nulls) != 2 || nulls[0].DeletedAt.Valid || !nulls[1].DeletedAt.Valid {
				t.Errorf("Raw into sql.NullTime = %+v, %v; want Bea's set alone", nulls, err)
			}
			as, err := db.Model[SDJAuthor]().WithTrashed().OrderBy(orm.Asc("id")).As[sdpRow]().All(ctx)
			if err != nil || renderSDP(as) != all {
				t.Errorf("As = %s, %v; want %s", renderSDP(as), err, all)
			}
			derived := db.Model[sdpRow]().FromSub("t", db.Model[SDJAuthor]().WithTrashed().Select("id", "name", "deleted_at")).
				OrderBy(orm.Asc("id"))
			rows, err := derived.All(ctx)
			if err != nil || renderSDP(rows) != all {
				rendered, _ := derived.SQL()
				t.Errorf("FromSub = %s, %v; want %s\n%s", renderSDP(rows), err, all, rendered)
			}
			if count, err := derived.Count(ctx); err != nil || count != 2 {
				t.Errorf("FromSub Count = %d, %v; want 2", count, err)
			}

			// The model hides Bea, before and after its type is read as a
			// projection.
			live := func(when string) {
				if count, err := db.Model[SDJAuthor]().Count(ctx); err != nil || count != 1 {
					t.Errorf("%s, the model counts %d, %v; want Ada alone", when, count, err)
				}
			}
			live("first")
			models, err := db.Raw[SDJAuthor](`SELECT id, name, deleted_at FROM orm_sdj_authors ORDER BY id`).All(ctx)
			if err != nil || len(models) != 2 || models[0].DeletedAt != nil || models[1].DeletedAt == nil {
				t.Errorf("Raw[SDJAuthor] = %+v, %v; want both, Bea's deleted_at set", models, err)
			}
			shaped, err := db.Model[SDJAuthor]().FromSub("t", db.Model[SDJAuthor]().WithTrashed()).OrderBy(orm.Asc("id")).All(ctx)
			if err != nil || len(shaped) != 2 || shaped[1].DeletedAt == nil {
				t.Errorf("FromSub as SDJAuthor = %+v, %v; want both, Bea's deleted_at set", shaped, err)
			}
			live("after")
		})
	}
}
