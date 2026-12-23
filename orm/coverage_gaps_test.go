package orm

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestConstraintErrorsAndClassChecks(t *testing.T) {
	cause := errors.New("driver detail")
	for _, tc := range []struct {
		kind  ConstraintKind
		text  string
		want  bool
		check func(error) bool
	}{
		{ConstraintUnique, "unique", true, IsUniqueViolation},
		{ConstraintForeignKey, "foreign key", true, IsForeignKeyViolation},
		{ConstraintNotNull, "not null", true, IsNotNullViolation},
		{ConstraintCheck, "check", true, IsCheckViolation},
		{ConstraintUnknown, "unknown", false, func(error) bool { return false }},
	} {
		constraint := &ConstraintError{
			Kind: tc.kind, Constraint: "users_email_key", Table: "users",
			Columns: []string{"email", "tenant_id"}, Cause: cause,
		}
		wrapped := fmt.Errorf("insert failed: %w", constraint)
		if got := tc.kind.String(); got != tc.text {
			t.Errorf("ConstraintKind.String() = %q, want %q", got, tc.text)
		}
		if !errors.Is(wrapped, ErrConstraint) || !errors.Is(wrapped, cause) || tc.check(wrapped) != tc.want {
			t.Errorf("constraint classification failed for %q", tc.text)
		}
		if got := constraint.Error(); got == "" {
			t.Errorf("ConstraintError.Error() is empty for %q", tc.text)
		}
		if constraint.Unwrap() != cause {
			t.Errorf("ConstraintError.Unwrap() = %v, want cause", constraint.Unwrap())
		}
	}
	if IsUniqueViolation(nil) || IsForeignKeyViolation(errors.New("other")) ||
		IsNotNullViolation(&ConstraintError{Kind: ConstraintUnique}) ||
		IsCheckViolation(&ConstraintError{Kind: ConstraintForeignKey}) {
		t.Fatal("constraint checks accepted an unrelated error")
	}
	if got := (&ConstraintError{Kind: ConstraintUnique}).Error(); got != "orm: unique constraint violated" {
		t.Fatalf("minimal constraint error = %q", got)
	}
}

func TestMappingUnsupportedAndIdentifierErrors(t *testing.T) {
	cause := errors.New("missing destination")
	mapping := newMappingError("User", "email", cause)
	if mapping.Error() != "orm: cannot map column \"email\" to User: missing destination" || !errors.Is(mapping, cause) {
		t.Fatalf("mapping error = %q, cause=%v", mapping.Error(), mapping.Unwrap())
	}
	if newMappingError("User", "email", nil).Error() != "orm: cannot map column \"email\" to User" {
		t.Fatal("mapping error without a cause has an unexpected message")
	}
	unsupported := &UnsupportedFeatureError{Dialect: "sqlite", Feature: "row locks"}
	if unsupported.Error() != "orm: sqlite does not support row locks" || !errors.Is(unsupported, ErrUnsupported) {
		t.Fatalf("unsupported feature error = %q", unsupported.Error())
	}
	for _, valid := range []string{"users", "_private", "a1", "Table_2026"} {
		if err := CheckIdentifier(valid); err != nil {
			t.Errorf("CheckIdentifier(%q) = %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "1users", "two words", "a-b", "x;DROP"} {
		if err := CheckIdentifier(invalid); !errors.Is(err, ErrInvalidIdentifier) {
			t.Errorf("CheckIdentifier(%q) = %v, want ErrInvalidIdentifier", invalid, err)
		}
	}
}

type coverageRowsResult struct {
	rows int64
	err  error
}

func (r coverageRowsResult) RowsAffected() (int64, error) { return r.rows, r.err }

func TestCheckRowsAffectedReportsZeroAndDriverErrors(t *testing.T) {
	if err := CheckRowsAffected(coverageRowsResult{rows: 1}); err != nil {
		t.Fatalf("positive rows: %v", err)
	}
	if err := CheckRowsAffected(coverageRowsResult{}); !errors.Is(err, ErrNoRowsAffected) {
		t.Fatalf("zero rows = %v, want ErrNoRowsAffected", err)
	}
	cause := errors.New("driver error")
	if err := CheckRowsAffected(coverageRowsResult{err: cause}); !errors.Is(err, cause) {
		t.Fatalf("driver error = %v", err)
	}
}

func TestPredicateAndOrderingConstructorsCompile(t *testing.T) {
	next := 1
	for _, predicate := range []Predicate{
		Eq("name", "Ada"), Ne("name", "Grace"), Gt("age", 18), Gte("age", 18),
		Lt("age", 65), Lte("age", 65), ColEq("users.id", "posts.user_id"),
		ColNe("users.id", "posts.user_id"), ColGt("users.age", "limits.age"),
		ColGte("users.age", "limits.age"), ColLt("users.age", "limits.age"),
		ColLte("users.age", "limits.age"), Like("name", "A%"), NotLike("name", "B%"),
		In("id", 1, 2), NotIn("id", 3, 4), IsNull("deleted_at"), IsNotNull("email"),
		Between("age", 18, 65), And(Eq("active", true), Or(Eq("role", "admin"), Eq("role", "owner"))),
		Not(Eq("blocked", true)), RawPredicate("score > ?", 10),
	} {
		query, _ := predicate.compile(SQLite(), &next)
		if query == "" {
			t.Errorf("predicate %#v compiled to empty SQL", predicate)
		}
	}
	for _, ordering := range []Ordering{Asc("name"), Desc("created_at"), RawOrdering("lower(name) ASC"), {}} {
		_, _ = ordering.compile(SQLite(), &next)
	}
	if Expr("COALESCE(?, 0)", 2).SQL == "" || NewField[User, int]("id").Column() != "id" {
		t.Fatal("expression or typed field constructor returned an empty value")
	}
}

func TestNamingAndMetadataHelpers(t *testing.T) {
	if ColumnName("CreatedAt") != "created_at" || TableNameFor("Category") != "categories" ||
		TableNameFor("") != "" || PivotColumnFor("Categories") != "category_id" {
		t.Fatal("naming helpers returned an unexpected result")
	}
	softDelete := &ModelInfo{SoftDelete: &FieldInfo{Column: "deleted_at"}}
	withoutSoftDelete := &ModelInfo{}
	if !softDelete.HasSoftDelete() || withoutSoftDelete.HasSoftDelete() {
		t.Fatal("HasSoftDelete() did not reflect model metadata")
	}
	composite := ModelInfo{PrimaryKeys: []FieldInfo{{Column: "a"}, {Column: "b"}}}
	single := ModelInfo{PrimaryKeys: []FieldInfo{{Column: "a"}}}
	if !composite.HasCompositeKey() || single.HasCompositeKey() {
		t.Fatal("HasCompositeKey() did not reflect the key count")
	}
}

func TestWrapTxCommitsTheExistingSQLTransaction(t *testing.T) {
	db := openTestDB(t)
	sqlTx, err := db.SQLDB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	tx := db.WrapTx(sqlTx)
	if tx.Dialect() != db.Dialect() {
		t.Fatal("wrapped transaction did not retain the database dialect")
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("wrapped transaction commit: %v", err)
	}
	if err := tx.Commit(); !errors.Is(err, ErrClosed) {
		t.Fatalf("second commit = %v, want ErrClosed", err)
	}
}

func TestAggregateHelpersAndOrderedQuery(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	for _, post := range []*Post{{UserID: 8, Title: "First"}, {UserID: 8, Title: "Second"}} {
		if _, err := db.Model[Post]().Create(ctx, post); err != nil {
			t.Fatal(err)
		}
	}
	query := db.Model[Post]().Where(Eq("user_id", 8)).OrderBy(Desc("id"))
	average, err := query.Avg[float64](ctx, "id")
	if err != nil || average != 1.5 {
		t.Fatalf("Avg(id) = %v, %v; want 1.5", average, err)
	}
	minimum, err := query.Min[int](ctx, "id")
	if err != nil || minimum != 1 {
		t.Fatalf("Min(id) = %d, %v; want 1", minimum, err)
	}
	maximum, err := query.Max[int](ctx, "id")
	if err != nil || maximum != 2 {
		t.Fatalf("Max(id) = %d, %v; want 2", maximum, err)
	}
}

func TestQueryTableDistinctAndRuntimeJoinBuilders(t *testing.T) {
	db := testDB(Postgres())
	query, args := db.Model[User]().Table("staff_users").Distinct().
		LeftJoin[Post](ColEq("posts.user_id", "staff_users.id")).
		JoinTable("departments", ColEq("departments.id", "staff_users.department_id")).
		LeftJoinTable("regions", ColEq("regions.id", "departments.region_id")).
		Where(Eq("staff_users.active", true)).SQL()
	for _, fragment := range []string{
		`SELECT DISTINCT`, `FROM "staff_users"`, `LEFT JOIN "posts"`,
		`INNER JOIN "departments"`, `LEFT JOIN "regions"`,
		`WHERE "staff_users"."active" = $1`,
	} {
		if !strings.Contains(query, fragment) {
			t.Errorf("query %q does not contain %q", query, fragment)
		}
	}
	if !reflect.DeepEqual(args, []any{true}) {
		t.Fatalf("query args = %#v", args)
	}

	configured := Open(nil, SQLite(), WithDialect(Postgres()))
	if configured.Dialect().Name() != "postgres" {
		t.Fatalf("WithDialect() left dialect %q", configured.Dialect().Name())
	}
	raw, rawArgs := db.Raw[User]("SELECT * FROM users WHERE id = $1", 17).SQL()
	if raw != "SELECT * FROM users WHERE id = $1" || !reflect.DeepEqual(rawArgs, []any{17}) {
		t.Fatalf("Raw().SQL() = %q, %#v", raw, rawArgs)
	}
}

func TestBelongsToRelationUpdatesAndClearsParentForeignKey(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	user := &User{Email: "relation-owner@example.com"}
	if _, err := db.Model[User]().Create(ctx, user); err != nil {
		t.Fatal(err)
	}
	post := &Post{Title: "belongs to"}
	if _, err := db.Model[Post]().Create(ctx, post); err != nil {
		t.Fatal(err)
	}

	handle := func() *RelationHandle[Post, User] {
		return db.Relation[Post, User](post, "Author")
	}
	if err := handle().Add(ctx, nil, user); err != nil {
		t.Fatalf("Add belongs-to association: %v", err)
	}
	if post.UserID != user.ID {
		t.Fatalf("Add stored user ID %d, want %d", post.UserID, user.ID)
	}
	var stored int
	if err := db.SQLDB().QueryRowContext(ctx, `SELECT user_id FROM posts WHERE id = ?`, post.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != user.ID {
		t.Fatalf("Add did not persist the foreign key: %d", stored)
	}

	if err := handle().Remove(ctx, nil, user); err != nil {
		t.Fatalf("Remove belongs-to association: %v", err)
	}
	if post.UserID != 0 {
		t.Fatalf("Remove left user ID %d, want zero", post.UserID)
	}
	if err := db.SQLDB().QueryRowContext(ctx, `SELECT user_id FROM posts WHERE id = ?`, post.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 0 {
		t.Fatalf("Remove did not persist clearing the foreign key: %d", stored)
	}
}

func TestRelationKeysNormalizeValuesForComparison(t *testing.T) {
	integer := 9
	var nilInteger *int
	for _, tc := range []struct {
		name  string
		value any
		want  any
		ok    bool
	}{
		{name: "int", value: int(9), want: int64(9), ok: true},
		{name: "int16", value: int16(9), want: int64(9), ok: true},
		{name: "uint64", value: uint64(9), want: int64(9), ok: true},
		{name: "float32", value: float32(1.5), want: float64(1.5), ok: true},
		{name: "string", value: "key", want: "key", ok: true},
		{name: "pointer", value: &integer, want: int64(9), ok: true},
		{name: "nil pointer", value: nilInteger},
		{name: "zero integer key", value: 0, want: int64(0), ok: true},
		{name: "slice", value: []int{1, 2}},
		{name: "comparable struct", value: struct{ ID int }{ID: 7}, want: struct{ ID int }{ID: 7}, ok: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := normalizeKey(reflect.ValueOf(tc.value))
			if ok != tc.ok || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("normalizeKey(%#v) = %#v, %v; want %#v, %v", tc.value, got, ok, tc.want, tc.ok)
			}
		})
	}

	for _, tc := range []struct {
		value any
		want  any
		ok    bool
	}{
		{value: nil},
		{value: int64(8), want: int64(8), ok: true},
		{value: int(8), want: int64(8), ok: true},
		{value: int32(8), want: int64(8), ok: true},
		{value: uint64(8), want: int64(8), ok: true},
		{value: float64(1.25), want: float64(1.25), ok: true},
		{value: "key", want: "key", ok: true},
		{value: []byte("key"), want: "key", ok: true},
		{value: true, want: true, ok: true},
	} {
		got, ok := normalizeScanned(tc.value)
		if ok != tc.ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("normalizeScanned(%#v) = %#v, %v; want %#v, %v", tc.value, got, ok, tc.want, tc.ok)
		}
	}
}

func TestRelationKeyResolutionReportsUnsupportedShapes(t *testing.T) {
	userInfo, err := modelInfoFor(reflect.TypeFor[User]())
	if err != nil {
		t.Fatal(err)
	}
	postInfo, err := modelInfoFor(reflect.TypeFor[Post]())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := relationKeys(userInfo, postInfo, userInfo.ByRelation["Posts"]); err != nil {
		t.Fatalf("has-many keys: %v", err)
	}
	if _, _, err := relationKeys(postInfo, userInfo, postInfo.ByRelation["Author"]); err != nil {
		t.Fatalf("belongs-to keys: %v", err)
	}
	if _, err := namedField(userInfo, "missing"); err == nil {
		t.Fatal("missing relation field was accepted")
	}
	if _, err := keyField(userInfo, ""); err != nil {
		t.Fatalf("single primary key lookup: %v", err)
	}

	compositeInfo, err := modelInfoFor(reflect.TypeFor[Enrollment]())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keyField(compositeInfo, ""); err == nil {
		t.Fatal("composite key without an explicit reference was accepted")
	}
	if _, _, err := relationKeys(userInfo, postInfo, RelationInfo{Kind: ManyToMany, Name: "Tags"}); err == nil {
		t.Fatal("many-to-many relation was accepted by the single-key loader")
	}
	if _, _, err := relationKeys(userInfo, postInfo, RelationInfo{Name: "unknown"}); err == nil {
		t.Fatal("relation without a kind was accepted")
	}
}
