package orm

import (
	"context"
	"strings"
	"testing"
)

type postPair struct {
	First  string
	Second string
}

// A table joined to itself needs two names: the query's Alias and the
// join's. Posts by the same author, paired.
func TestAliasesSelfJoin(t *testing.T) {
	db, ctx := seedSubqueryData(t), context.Background() // posts a, b by user 1; c by user 2
	pairs, err := db.Model[Post]().Alias("p").
		JoinAs[Post]("q", And(ColEq("q.user_id", "p.user_id"), ColLt("p.id", "q.id"))).
		SelectExpr(Expr(`"p"."title" AS first`), Expr(`"q"."title" AS second`)).
		As[postPair]().All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 1 || pairs[0].First != "a" || pairs[0].Second != "b" {
		t.Fatalf("got %+v", pairs)
	}

	left, err := db.Model[User]().Alias("u").
		LeftJoinTableAs("posts", "mine", ColEq("mine.user_id", "u.id")).
		Where(IsNull("mine.id")).OrderBy(Asc("u.id")).All(ctx)
	if err != nil || len(left) != 2 {
		t.Fatalf("users with no posts: %d, %v", len(left), err)
	}

	if _, err := db.Model[User]().Alias("u").Where(Eq("u.id", 1)).DeleteAll(ctx); err == nil {
		t.Fatal("a DeleteAll with an Alias ran")
	}
}

// The implicit filters name the alias, or they would name a table the
// statement no longer calls by that name.
func TestImplicitFiltersUseTheAlias(t *testing.T) {
	db, ctx := openTenantDB(t)
	seedTwoTenants(t, db, ctx)
	var rendered string
	var docs []Doc
	err := db.TenantTx(ctx, alpha, func(tx *Tx) error {
		q := tx.Model[Doc]().Alias("d").JoinTableAs("doc_notes", "n", ColEq("n.doc_id", "d.id"))
		rendered, _ = q.SQL()
		var err error
		docs, err = q.All(ctx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rendered, `"d"."workspace_id" = ?`) || !strings.Contains(rendered, `"d"."deleted_at" IS NULL`) ||
		!strings.Contains(rendered, `FROM "docs" AS "d" INNER JOIN "doc_notes" AS "n"`) {
		t.Fatalf("got %s", rendered)
	}
	if len(docs) != 1 || docs[0].WorkspaceID != alpha {
		t.Fatalf("got %+v", docs)
	}
}
