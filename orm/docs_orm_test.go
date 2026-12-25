package orm_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"lemmego.org/orm"
)

// The ORM section of the docs site, compiled.
//
// Every predicate, query chain, write, relation and pagination call the
// pages at /docs/orm make, with the arity they are documented with. The
// migration docs shipped four years of calls that did not exist because
// nothing ever compiled them; this is the cheap half of not repeating that.
//
// Nothing here opens a database. What is being checked is the signature,
// which the compiler settles without one.

type docUser struct {
	ID        int        `orm:"primaryKey;autoIncrement"`
	Name      string     `orm:"column:name"`
	Email     string     `orm:"column:email"`
	Active    bool       `orm:"column:active"`
	Age       int        `orm:"column:age"`
	CreatedAt time.Time  `orm:"column:created_at"`
	DeletedAt *time.Time `orm:"column:deleted_at"`
	Posts     []docPost  `orm:"hasMany:UserID"`
}

type docPost struct {
	ID        int    `orm:"primaryKey;autoIncrement"`
	UserID    int    `orm:"column:user_id"`
	Title     string `orm:"column:title"`
	Published bool   `orm:"column:published"`
}

// queries.md and _index.md: the predicate vocabulary.
func TestDocsPredicates(t *testing.T) {
	for _, p := range []orm.Predicate{
		orm.Eq("active", true),
		orm.Ne("role", "admin"),
		orm.Gt("age", 18),
		orm.Gte("age", 18),
		orm.Lt("age", 65),
		orm.Lte("age", 65),
		orm.IsNull("deleted_at"),
		orm.IsNotNull("verified_at"),
		orm.Between("age", 18, 65),
		orm.Like("name", "%ada%"),
		orm.In("id", 1, 2, 3),
		orm.And(orm.Eq("active", true), orm.Gt("age", 18)),
		orm.Or(orm.Eq("role", "admin"), orm.Eq("role", "owner")),
		orm.Not(orm.Eq("banned", true)),
		orm.RawPredicate(`(published_at, id) < (?, ?)`, time.Now(), 1),
	} {
		// A zero Predicate compiles to a WHERE that matches nothing, which
		// is the failure worth catching: a helper that quietly built one
		// would turn a filtered query into an empty result.
		if p.IsZero() {
			t.Error("a documented predicate built the zero value, which matches nothing")
		}
	}

	// Ordering helpers.
	_ = orm.Desc("created_at")
	_ = orm.Asc("name")
}

// The query chain the pages build, compiled against the real builder.
func documentedQueryChain(db *orm.DB, ctx context.Context) {
	_, _ = db.Model[docUser]().
		Where(orm.Eq("active", true)).
		With("Posts").
		OrderBy(orm.Desc("created_at")).
		Limit(20).
		Offset(0).
		All(ctx)

	_, _ = db.Model[docUser]().Where(orm.Eq("id", 1)).First(ctx)
	_, _ = db.Model[docUser]().Count(ctx)
	_, _ = db.Model[docUser]().Exists(ctx)
	_, _ = db.Model[docPost]().GroupBy("user_id").Count(ctx)
	_, _ = db.Model[docPost]().Select("user_id").Distinct().Count(ctx)
	_, _ = db.Model[docPost]().GroupBy("user_id").Having(orm.RawPredicate("COUNT(*) > ?", 1)).Sum[int64](ctx, "id")

	// Generic methods on a concrete type, which is what lets the result type
	// change — and the reason Query is concrete rather than an interface.
	_, _ = db.Model[docUser]().Pluck[string](ctx, "email")
	_, _ = db.Model[docUser]().Sum[int64](ctx, "age")

	// Soft deletes.
	_, _ = db.Model[docUser]().WithTrashed().All(ctx)
	_, _ = db.Model[docUser]().OnlyTrashed().All(ctx)

	// Pagination.
	page, _ := db.Model[docUser]().Paginate(ctx, 1, 20)
	if page != nil {
		_ = page.HasNext()
		_ = page.HasPrev()
	}
	simple, _ := db.Model[docUser]().SimplePaginate(ctx, 1, 20)
	if simple != nil {
		_ = simple.HasNext()
		_ = simple.HasPrev()
		_ = simple.HasMore
	}
}

// writes.md
func documentedWrites(db *orm.DB, ctx context.Context) {
	user := &docUser{Name: "Ada"}

	_, _ = db.Model[docUser]().Create(ctx, user)
	_, _ = db.Model[docUser]().CreateBatch(ctx, []*docUser{user})
	_, _ = db.Model[docUser]().Update(ctx, user)
	_, _ = db.Model[docUser]().Delete(ctx, user)

	// Bulk mutations refuse to run without a predicate.
	_, _ = db.Model[docUser]().
		Where(orm.Lt("last_seen", time.Now())).
		UpdateAll(ctx, map[string]any{"active": false})
	_, _ = db.Model[docUser]().
		Where(orm.Eq("active", false)).
		DeleteAll(ctx)

	// An atomic increment.
	_, _ = db.Model[docPost]().Where(orm.Eq("id", 1)).
		UpdateAll(ctx, map[string]any{"views": orm.Expr("views + ?", 1)})

	// A joined bulk write.
	_, _ = db.Model[docUser]().
		Join[docPost](orm.ColEq("doc_posts.user_id", "doc_users.id")).
		Where(orm.Eq("doc_posts.published", true)).
		UpdateAll(ctx, map[string]any{"name": orm.Expr("doc_posts.title")})

	// Limited bulk writes, and deleting in batches.
	_, _ = db.Model[docUser]().
		Where(orm.Lt("created_at", time.Now())).
		OrderBy(orm.Asc("id")).
		Limit(5000).
		DeleteAll(ctx)
	var deleted int64
	deleted, _ = db.Model[docUser]().Where(orm.Lt("created_at", time.Now())).DeleteInBatches(ctx, 5000)
	_ = deleted

	// The sentinels the page names.
	_ = errors.Is(nil, orm.ErrNotFound)
	_ = errors.Is(nil, orm.ErrUnsafeMutation)

	var constraint *orm.ConstraintError
	_ = errors.As(errors.New("x"), &constraint)
	_ = orm.IsUniqueViolation(errors.New("x"))
}

// relationships.md
func documentedRelations(db *orm.DB, ctx context.Context) {
	user := &docUser{ID: 1}
	post := &docPost{ID: 1}

	// A generic method on *DB, so the two type parameters are explicit and
	// the handle is typed on both sides.
	rel := db.Relation[docUser, docPost](user, "Posts")
	_ = rel.Add(ctx, post)
	_ = rel.Remove(ctx, post)
	_ = rel.Load(ctx)
}

type docGuard struct {
	ID     int `orm:"primaryKey;autoIncrement"`
	UserID int
}

func documentedAdvancedQueries(db *orm.DB, ctx context.Context) {
	query := db.Model[docUser]().
		Join[docPost](orm.ColEq("doc_posts.user_id", "doc_users.id")).
		SelectExpr(orm.Expr(`doc_users.id AS user_id`), orm.Expr(`lower(doc_users.email) AS email`))
	_, _ = query.As[docUser]().All(ctx)

	// queries.md: a join read into a row type, with its columns named.
	type userPostRow struct {
		Email string
		Title string
	}
	_, _ = db.Model[docUser]().
		Join[docPost](orm.ColEq("doc_posts.user_id", "doc_users.id")).
		Select("doc_users.email", "doc_posts.title").
		As[userPostRow]().
		All(ctx)

	guard := db.Model[docGuard]().Where(orm.Eq("user_id", 1))
	_, _ = orm.CreateIf(ctx, db.Model[docPost](), &docPost{UserID: 1}, guard)
	_, _ = db.Model[docUser]().UpsertExprWhere(ctx, &docUser{Email: "ada@example.test"},
		[]string{"email"}, map[string]orm.SQLExpr{"active": orm.Expr("EXCLUDED.active")},
		orm.ColGte("excluded.created_at", "doc_users.created_at"))
	_, _ = db.Model[docUser]().Where(orm.Eq("id", 1)).UpdateAll(ctx, map[string]any{"created_at": orm.Expr("now()")})
	_, _ = db.Model[docUser]().InsertIgnoreReturning(ctx, &docUser{Email: "ada@example.test"}, "email")

	var sqlTx *sql.Tx
	wrapped := db.WrapTx(sqlTx)
	_ = wrapped.BindTenant(ctx, "workspace-id")
}

// writes.md, "Locking rows".
func documentedRowLocks(db *orm.DB, ctx context.Context) {
	_ = db.Transaction(ctx, func(tx *orm.Tx) error {
		_, _ = tx.Model[docPost]().
			Where(orm.Eq("published", false)).
			OrderBy(orm.Asc("id")).
			Limit(3).
			ForUpdate().SkipLocked().
			All(ctx)
		_, _ = tx.Model[docPost]().Where(orm.Eq("user_id", 1)).ForUpdate().Count(ctx)
		_, _ = tx.Model[docUser]().Where(orm.Eq("id", 1)).ForShare().NoWait().First(ctx)
		_, _ = tx.Model[docUser]().
			LeftJoin[docPost](orm.ColEq("doc_posts.user_id", "doc_users.id")).
			ForUpdateOf("doc_users").
			All(ctx)
		_, _ = tx.Model[docUser]().ForShareOf("doc_users").Exists(ctx)
		return nil
	})
	_ = errors.Is(nil, orm.ErrLockOutsideTransaction)
	_ = orm.MariaDB()
}

// field-descriptors.md, "Updating with them".
func documentedUpdateSet(db *orm.DB, ctx context.Context) {
	active := orm.NewField[docUser, bool]("active")
	age := orm.NewField[docUser, int]("age")
	_, _ = db.Model[docUser]().Where(age.Lt(18)).UpdateSet(ctx, active.Set(false), age.SetExpr(orm.Expr("age + ?", 1)))
}

// queries.md, "Column names and expressions".
func documentedExpressions(db *orm.DB, ctx context.Context) {
	_, _ = db.Model[docUser]().Where(orm.RawPredicate("lower(email) = ?", "x")).All(ctx)
	_, _ = db.Model[docUser]().SelectExpr(orm.Expr("lower(email) AS email")).As[docUser]().All(ctx)
	_, _ = db.Model[docUser]().Select("age").GroupByExpr(orm.Expr("date(created_at)")).All(ctx)
	_, _ = db.Model[docUser]().OrderBy(orm.RawOrdering("lower(name) ASC")).All(ctx)
	_, _ = db.Model[docUser]().Select("age").GroupBy("age").Having(orm.RawPredicate("COUNT(*) > ?", 5)).All(ctx)
	_, _ = db.Model[docUser]().Select("email AS contact").All(ctx)
	_, _ = db.Model[docUser]().Select("*").All(ctx)
	_, _ = db.Model[docUser]().Alias("u").Select("u.*").All(ctx)
	_ = errors.Is(nil, orm.ErrInvalidIdentifier)
}

// queries.md, "Results that change type": aliases.
func documentedAliases(db *orm.DB, ctx context.Context) {
	_, _ = db.Model[docUser]().Alias("u").
		LeftJoinAs[docUser]("other", orm.ColEq("other.email", "u.email")).
		JoinTableAs("doc_posts", "p", orm.ColEq("p.user_id", "u.id")).
		LeftJoinTableAs("doc_posts", "q", orm.ColEq("q.user_id", "u.id")).
		JoinAs[docPost]("r", orm.ColEq("r.user_id", "u.id")).
		SelectExpr(orm.Expr("u.name AS name")).
		As[docUser]().All(ctx)
}

// queries.md, "Time budgets".
func documentedTimeBudget(db *orm.DB, ctx context.Context) {
	_, err := db.Model[docUser]().Where(orm.Eq("active", true)).MaxExecutionTime(2 * time.Second).All(ctx)
	_ = errors.Is(err, orm.ErrStatementTimeout)
	_, _ = db.Raw[int64]("SELECT COUNT(*) FROM doc_users").MaxExecutionTime(time.Second).All(ctx)
}

// writes.md, "Upserts".
func documentedUpsertBatch(db *orm.DB, ctx context.Context) {
	_, _ = db.Model[docUser]().UpsertBatch(ctx, []*docUser{{Email: "ada@example.test"}}, []string{"email"},
		map[string]orm.SQLExpr{"name": orm.Inserted("name"), "created_at": orm.Expr("?", time.Now().UTC())})
}

// writes.md, "Copying rows with a query".
func documentedInsertSelect(db *orm.DB, ctx context.Context) {
	_, _ = orm.InsertSelect(ctx, db.Model[docGuard](), []string{"user_id"},
		db.Model[docPost]().Select("user_id").Where(orm.Eq("published", true)),
		orm.OnConflictDoNothing("user_id"))
	_, _ = orm.InsertSelect(ctx, db.Model[docGuard](), []string{"id", "user_id"},
		db.Model[docPost]().Select("id", "user_id"),
		orm.OnConflictUpdate([]string{"id"}, "user_id"))
}

// queries.md, "Subqueries".
func documentedSubqueries(db *orm.DB, ctx context.Context) {
	paying := db.Model[docPost]().Select("user_id").Where(orm.Eq("published", true))
	_, _ = db.Model[docUser]().Where(orm.InQuery("id", paying)).All(ctx)
	_, _ = db.Model[docUser]().Where(orm.NotInQuery("id", paying)).All(ctx)
	theirs := db.Model[docPost]().Where(orm.ColEq("doc_posts.user_id", "doc_users.id"))
	_, _ = db.Model[docUser]().Where(orm.ExistsQuery(theirs)).All(ctx)
	_, _ = db.Model[docUser]().Where(orm.NotExistsQuery(theirs)).All(ctx)
	count := theirs.SelectExpr(orm.Expr("COUNT(*)"))
	_, _ = db.Model[docUser]().Select("id").SelectExpr(orm.Sub(count).As("posts")).As[docUser]().All(ctx)
	_, _ = db.Model[docUser]().Where(orm.Eq("active", true)).UpdateAll(ctx, map[string]any{"age": orm.Sub(count)})
	totals := db.Model[docPost]().Select("user_id").SelectExpr(orm.Expr("COUNT(*) AS posts")).GroupBy("user_id")
	_, _ = db.Model[docPost]().FromSub("totals", totals).Where(orm.Gt("posts", 1)).All(ctx)
}

// raw-sql.md: Raw and Exec with ? placeholders, ??, InList and Verbatim.
func documentedRawSQL(ctx context.Context, ids []int64) {
	type postStat struct {
		UserID int64 `orm:"column:user_id"`
		Total  int64 `orm:"column:total"`
	}
	_, _ = orm.Raw[postStat]("SELECT user_id, COUNT(*) AS total FROM posts WHERE published = ? GROUP BY user_id", true).All(ctx)
	res, _ := orm.Exec(ctx, "UPDATE posts SET published = ? WHERE user_id = ?", false, 1)
	_, _ = res.RowsAffected()
	_, _ = orm.Raw[postStat]("SELECT id FROM docs WHERE data ?? 'key' AND owner_id = ?", 1).All(ctx)
	_, _ = orm.Exec(ctx, orm.Verbatim("SELECT data ? 'key' FROM docs WHERE id = $1"), 1)
	_, _ = orm.Exec(ctx, "UPDATE posts SET published = ? WHERE id IN (?)", false, orm.InList(ids))
	q := orm.Model[docPost]()
	if len(ids) > 0 {
		q = q.Where(orm.RawPredicate("id NOT IN (?)", orm.InList(ids)))
	}
	_, _ = q.All(ctx)
	_, _ = orm.Model[docUser]().Where(orm.Eq("active", true), orm.RawPredicate("tags ?? ?", "featured")).
		OrderBy(orm.RawOrdering("(name = ?) DESC", "x"), orm.Asc("name")).Limit(20).All(ctx)
	_ = errors.Is(nil, orm.ErrArgumentCount) || errors.Is(nil, orm.ErrMixedPlaceholders) || errors.Is(nil, orm.ErrEmptyNotIn)
}

func TestDocsOrmSurfaceCompiles(t *testing.T) {
	// Referenced rather than called: each needs a live connection, and the
	// signature is what is being checked.
	_ = documentedQueryChain
	_ = documentedWrites
	_ = documentedRelations
	_ = documentedAdvancedQueries
	_ = documentedRowLocks
	_ = documentedSubqueries
	_ = documentedInsertSelect
	_ = documentedUpsertBatch
	_ = documentedTimeBudget
	_ = documentedAliases
	_ = documentedUpdateSet
	_ = documentedExpressions
	_ = documentedRawSQL
}
