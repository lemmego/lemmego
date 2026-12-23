package ormconnector

import (
	"context"
	"testing"

	"lemmego.org/orm"
)

type jobPair struct {
	Lower  int
	Higher int
}

func TestIntegrationAliases(t *testing.T) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			db := openLockBackend(t, b) // jobs 1-3, one note on job 1
			// Jobs paired with every later job: the table joined to itself.
			pairs, err := db.Model[LockJob]().Alias("j").
				JoinAs[LockJob]("later", orm.ColLt("j.id", "later.id")).
				SelectExpr(orm.Expr("j.id AS lower"), orm.Expr("later.id AS higher")).
				OrderBy(orm.Asc("j.id"), orm.Asc("later.id")).
				As[jobPair]().All(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(pairs) != 3 || pairs[0] != (jobPair{1, 2}) || pairs[2] != (jobPair{2, 3}) {
				t.Fatalf("got %+v", pairs)
			}
			unnoted, err := db.Model[LockJob]().Alias("j").
				LeftJoinTableAs("orm_lock_notes", "n", orm.ColEq("n.job_id", "j.id")).
				Where(orm.IsNull("n.id")).Count(ctx)
			if err != nil || unnoted != 2 {
				t.Fatalf("jobs without a note: %d, %v", unnoted, err)
			}
		})
	}
}
