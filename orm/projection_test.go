package orm

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

type postAuthorRow struct {
	Title  string
	Author string
}

// TestAsProjectionRendersWhatTheQueryRenders: a Projection forwards to the
// query's state, so a builder applied after As renders what it renders
// before it.
func TestAsProjectionRendersWhatTheQueryRenders(t *testing.T) {
	for _, dialect := range []Dialect{Postgres(), MySQL(), SQLite()} {
		db := testDB(dialect)
		base := func() *Query[User] {
			return db.Model[User]().Where(Gt("created_at", 1)).Select("email_address")
		}
		cases := []struct {
			name  string
			query *Query[User]
			as    *Projection[UserEmail]
		}{
			{"plain", base(), base().As[UserEmail]()},
			{"narrowed",
				base().Where(Eq("id", 2)).OrderBy(Desc("id")).Limit(5).Offset(10),
				base().As[UserEmail]().Where(Eq("id", 2)).OrderBy(Desc("id")).Limit(5).Offset(10)},
			{"grouped",
				base().SelectExpr(Expr("COUNT(*) AS n")).GroupBy("email_address").Having(RawPredicate("COUNT(*) > ?", 1)),
				base().As[UserEmail]().SelectExpr(Expr("COUNT(*) AS n")).GroupBy("email_address").Having(RawPredicate("COUNT(*) > ?", 1))},
			{"selected after", db.Model[User]().Select("email_address"), db.Model[User]().As[UserEmail]().Select("email_address")},
			{"newest", base().Latest(), base().As[UserEmail]().Latest()},
			{"oldest", base().Oldest("id"), base().As[UserEmail]().Oldest("id")},
		}
		if _, locks := dialect.(LockingDialect); locks {
			cases = append(cases,
				struct {
					name  string
					query *Query[User]
					as    *Projection[UserEmail]
				}{"for update", base().ForUpdate(), base().As[UserEmail]().ForUpdate()},
				struct {
					name  string
					query *Query[User]
					as    *Projection[UserEmail]
				}{"for share", base().ForShare(), base().As[UserEmail]().ForShare()})
		}
		for _, c := range cases {
			wantSQL, wantArgs := c.query.SQL()
			gotSQL, gotArgs := c.as.SQL()
			if wantSQL == "" || gotSQL != wantSQL || !reflect.DeepEqual(gotArgs, wantArgs) {
				t.Errorf("%s %s:\nAs    %s %v\nQuery %s %v", dialect.Name(), c.name, gotSQL, gotArgs, wantSQL, wantArgs)
			}
		}
	}
}

// TestAsProjectionReads runs each of a Projection's terminals against a
// database.
func TestAsProjectionReads(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 3, 2, 0)

	emails := func() *Projection[UserEmail] {
		return db.Model[User]().Where(Gt("created_at", 0)).As[UserEmail]().OrderBy(Asc("id"))
	}
	rows, err := emails().All(ctx)
	if err != nil || len(rows) != 2 || rows[0].Email != "user1@example.com" || rows[1].Email != "user2@example.com" {
		t.Fatalf("All = %+v, %v; want user1 and user2", rows, err)
	}
	first, err := emails().Where(Eq("id", 3)).First(ctx)
	if err != nil || first.Email != "user2@example.com" {
		t.Fatalf("First = %+v, %v; want user2", first, err)
	}
	if _, err := emails().Where(Eq("id", 99)).First(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("First of nothing = %v; want ErrNotFound", err)
	}
	if count, err := emails().Count(ctx); err != nil || count != 2 {
		t.Fatalf("Count = %d, %v; want 2", count, err)
	}
	if found, err := emails().Where(Eq("id", 99)).Exists(ctx); err != nil || found {
		t.Fatalf("Exists of nothing = %v, %v; want false", found, err)
	}
	page, err := emails().Paginate(ctx, 2, 1)
	if err != nil || page.Total != 2 || page.TotalPages != 2 || len(page.Items) != 1 || page.Items[0].Email != "user2@example.com" {
		t.Fatalf("Paginate(2, 1) = %+v, %v; want user2 of 2", page, err)
	}

	joined, err := db.Model[Post]().Alias("p").
		JoinAs[User]("u", ColEq("u.id", "p.user_id")).
		Select("p.title", "u.email_address AS author").
		As[postAuthorRow]().
		Where(Eq("u.email_address", "user1@example.com")).
		OrderBy(Asc("p.id")).
		All(ctx)
	if err != nil || len(joined) != 2 || joined[0].Title != "post 1-0" || joined[0].Author != "user1@example.com" {
		t.Fatalf("joined projection = %+v, %v", joined, err)
	}
}

// TestAsProjectionRunsOnTheContextsConnection: a projection of orm.Model
// binds when it runs, as the query does.
func TestAsProjectionRunsOnTheContextsConnection(t *testing.T) {
	db := openTestDB(t)
	seedUsersWithPosts(t, db, 2, 0, 0)
	ctx := WithConnection(context.Background(), db)
	rows, err := Model[User]().As[UserEmail]().OrderBy(Asc("id")).All(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("ambient As = %+v, %v; want 2 rows", rows, err)
	}
	if _, err := Model[User]().As[UserEmail]().All(context.Background()); !errors.Is(err, ErrNoConnection) {
		t.Fatalf("ambient As without a connection = %v; want ErrNoConnection", err)
	}
}

// TestQueryAndProjectionStayCheapToInstantiate guards the layout that keeps
// a model's compile cost down. Every method of Query[T] and Projection[R] is
// compiled again for each type argument, and a promoted method is compiled
// twice over (a shaped copy and a wrapper), so the state is a named field —
// embedding it would promote every one of its methods — and a Projection
// keeps to the methods a read needs.
func TestQueryAndProjectionStayCheapToInstantiate(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeFor[Query[User]](), reflect.TypeFor[Projection[User]]()} {
		if typ.NumField() != 1 || typ.Field(0).Anonymous || typ.Field(0).Type != reflect.TypeFor[queryState]() {
			t.Errorf("%s must hold its queryState as its one named field", typ)
		}
	}
	if n := reflect.TypeFor[*Projection[User]]().NumMethod(); n > 18 {
		t.Errorf("Projection has %d methods; each is compiled for every row type, so keep it to what a read needs", n)
	}
}
