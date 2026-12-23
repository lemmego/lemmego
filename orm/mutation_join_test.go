package orm

import (
	"context"
	"strings"
	"testing"
)

// Joined bulk writes on SQLite: UPDATE … FROM, and DELETE by rowid. The
// fixture is seedSubqueryData's: users 1-4, posts a and b by user 1, c by 2.
func TestJoinedMutationsOnSQLite(t *testing.T) {
	ctx := context.Background()
	joined := func(db *DB) *Query[User] {
		return db.Model[User]().Join[Post](ColEq("posts.user_id", "users.id"))
	}

	db := seedSubqueryData(t)
	if _, err := joined(db).Where(Eq("posts.title", "a")).UpdateAll(ctx, map[string]any{"email_address": "writer"}); err != nil {
		t.Fatal(err)
	}
	if got := emails(t, db.Model[User]()); got != "writer,user1,user2,user3" {
		t.Errorf("update: %s", got)
	}
	// A value from the joined table, and a qualified target column.
	if _, err := joined(db).Where(Eq("posts.title", "c")).UpdateAll(ctx, map[string]any{"users.email_address": Expr("posts.title")}); err != nil {
		t.Fatal(err)
	}
	if got := emails(t, db.Model[User]()); got != "writer,c,user2,user3" {
		t.Errorf("update from the join: %s", got)
	}
	// Limited, through the same join.
	if _, err := joined(db).Where(Gte("posts.id", 1)).OrderBy(Desc("users.id")).Limit(1).
		UpdateAll(ctx, map[string]any{"email_address": "last"}); err != nil {
		t.Fatal(err)
	}
	if got := emails(t, db.Model[User]()); got != "writer,last,user2,user3" {
		t.Errorf("limited update: %s", got)
	}
	if _, err := db.Model[User]().LeftJoin[Post](ColEq("posts.user_id", "users.id")).Where(IsNull("posts.id")).
		UpdateAll(ctx, map[string]any{"email_address": "x"}); err == nil {
		t.Error("a LEFT JOIN update ran on SQLite, which has inner joins only in UPDATE … FROM")
	}

	if _, err := joined(db).Where(Eq("posts.title", "c")).DeleteAll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := emails(t, db.Model[User]()); got != "writer,user2,user3" {
		t.Errorf("delete: %s", got)
	}
	// A LEFT JOIN delete works through rowid: users without posts.
	if _, err := db.Model[User]().LeftJoin[Post](ColEq("posts.user_id", "users.id")).Where(IsNull("posts.id")).DeleteAll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := emails(t, db.Model[User]()); got != "writer" {
		t.Errorf("left join delete: %s", got)
	}
}

func TestJoinedMutationSQLOnEachDialect(t *testing.T) {
	build := func(dialect Dialect) *Query[User] {
		return testDB(dialect).Model[User]().Join[Post](ColEq("posts.user_id", "users.id")).Where(Eq("posts.title", "t"))
	}
	for _, c := range []struct {
		dialect      Dialect
		update, drop string
	}{
		{MySQL(),
			"UPDATE `users` INNER JOIN `posts` ON `posts`.`user_id` = `users`.`id` SET `users`.`email_address` = ? WHERE `posts`.`title` = ?",
			"DELETE `users` FROM `users` INNER JOIN `posts` ON `posts`.`user_id` = `users`.`id` WHERE `posts`.`title` = ?"},
		{Postgres(),
			`UPDATE "users" SET "email_address" = $1 FROM "posts" WHERE "posts"."user_id" = "users"."id" AND "posts"."title" = $2`,
			`DELETE FROM "users" USING "posts" WHERE "posts"."user_id" = "users"."id" AND "posts"."title" = $1`},
		{SQLite(),
			`UPDATE "users" SET "email_address" = ? FROM "posts" WHERE "posts"."user_id" = "users"."id" AND "posts"."title" = ?`,
			`DELETE FROM "users" WHERE rowid IN (SELECT "users".rowid FROM "users" INNER JOIN "posts" ON "posts"."user_id" = "users"."id" WHERE "posts"."title" = ?)`},
	} {
		update, _, err := build(c.dialect).UpdateAllSQL(map[string]any{"email_address": "x"})
		if err != nil || update != c.update {
			t.Errorf("%s update:\ngot  %s %v\nwant %s", c.dialect.Name(), update, err, c.update)
		}
		drop, _, err := build(c.dialect).DeleteAllSQL()
		if err != nil || drop != c.drop {
			t.Errorf("%s delete:\ngot  %s %v\nwant %s", c.dialect.Name(), drop, err, c.drop)
		}
	}

	// PostgreSQL limits through the key; MySQL cannot limit a joined write.
	limited, _, err := build(Postgres()).OrderBy(Asc("users.id")).Limit(2).DeleteAllSQL()
	if err != nil || !strings.HasSuffix(limited, `AND "users"."id" IN (SELECT "users"."id" FROM "users" INNER JOIN "posts" ON "posts"."user_id" = "users"."id" WHERE "posts"."title" = $2 ORDER BY "users"."id" ASC LIMIT $3)`) {
		t.Errorf("postgres limited delete: %s %v", limited, err)
	}
	if _, _, err := build(MySQL()).Limit(2).DeleteAllSQL(); err == nil {
		t.Error("MySQL limited a joined delete")
	}
	if _, _, err := testDB(Postgres()).Model[User]().LeftJoin[Post](ColEq("posts.user_id", "users.id")).Where(IsNull("posts.id")).DeleteAllSQL(); err == nil {
		t.Error("PostgreSQL ran a LEFT JOIN delete")
	}
}

// Beside a join, the soft-delete filter names its table, as the tenant
// filter does: a joined table with its own deleted_at made it ambiguous.
func TestSoftDeleteFilterIsQualifiedBesideAJoin(t *testing.T) {
	query, _, err := testDB(Postgres()).Model[Article]().JoinTable("tickets", ColEq("tickets.id", "articles.id")).buildSelect("1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, `"articles"."deleted_at" IS NULL`) {
		t.Fatalf("the soft-delete filter is not qualified: %s", query)
	}
	plain, _, _ := testDB(Postgres()).Model[Article]().buildSelect("1")
	if !strings.Contains(plain, `WHERE "deleted_at" IS NULL`) {
		t.Fatalf("without a join it changed: %s", plain)
	}
}
