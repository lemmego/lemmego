package gpa

import (
	"context"
	"testing"
)

func TestQueryOptionsApplyToQuery(t *testing.T) {
	q := NewQuery()
	condition := WhereCondition("age", OpGreaterThan, 18)
	options := []QueryOption{
		Where("active", OpEqual, true), And(condition), Or(condition),
		AndOption(condition), OrOption(condition), WhereIn("id", []interface{}{1, 2}),
		WhereLike("name", "A%"), WhereNull("deleted_at"), WhereNotNull("email"),
		OrderBy("name", OrderAsc), Limit(10), Offset(20), Fields("id", "name"),
		Join(JoinLeft, "teams", "teams.id = users.team_id", "team"),
		GroupBy("team_id"), Having("COUNT(*)", OpGreaterThan, 1), Distinct(),
		Lock(LockExclusive), Preload("Team", "Profile"),
		ExistsSubQuery(NewQuery()), NotExistsSubQuery(NewQuery()),
		InSubQuery("id", NewQuery()), NotInSubQuery("id", NewQuery()),
		ScalarSubQuery("score", OpGreaterThan, NewQuery()),
		WhereSubQuery("score", OpEqual, NewQuery()),
		CorrelatedSubQuery("user_id", OpEqual, NewQuery(), "id"),
	}
	for _, option := range options {
		option.Apply(q)
	}
	if len(q.Conditions) != 16 || len(q.Orders) != 1 || q.Limit == nil || *q.Limit != 10 || q.Offset == nil || *q.Offset != 20 {
		t.Fatalf("query options were not applied: %#v", q)
	}
	if len(q.Fields) != 2 || len(q.Joins) != 1 || len(q.Groups) != 1 || len(q.Having) != 1 || !q.Distinct || q.Lock != LockExclusive || len(q.Preloads) != 2 || len(q.SubQueries) != 5 {
		t.Fatalf("query options omitted a field: %#v", q)
	}
}

func TestConditionsAndSubqueryStrings(t *testing.T) {
	condition := BasicCondition{FieldName: "age", Op: OpEqual, Val: 21}
	if condition.Field() != "age" || condition.Operator() != OpEqual || condition.Value() != 21 || condition.String() != "age = ?" {
		t.Fatalf("basic condition = %#v", condition)
	}
	if (CompositeCondition{}).String() != "" {
		t.Fatal("empty composite condition should render empty")
	}
	composite := CompositeCondition{Conditions: []Condition{condition, WhereCondition("active", OpEqual, true)}, Logic: LogicAnd}
	if got := composite.String(); got != "(age = ? AND active = ?)" {
		t.Fatalf("composite condition = %q", got)
	}
	query := NewQuery()
	for _, tc := range []struct {
		typ  SubQueryType
		want string
	}{
		{SubQueryExists, "EXISTS (<Query>)"},
		{SubQueryNotExists, "NOT EXISTS (<Query>)"},
		{SubQueryIn, "user_id IN (<Query>)"},
		{SubQueryNotIn, "user_id NOT IN (<Query>)"},
		{SubQueryScalar, "user_id > (<Query>)"},
	} {
		got := (SubQueryCondition{FieldName: "user_id", SubQuery: SubQuery{Query: query, Type: tc.typ, Operator: OpGreaterThan}}).String()
		if got != tc.want {
			t.Errorf("subquery type %s = %q, want %q", tc.typ, got, tc.want)
		}
	}
	if (*Query)(nil).String() != "" || query.String() != "<Query>" {
		t.Fatal("Query.String did not handle nil and normal query values")
	}
}

type builderRepository struct {
	Repository[struct{}]
	queryOptions []QueryOption
	queryOneOpts []QueryOption
	countOptions []QueryOption
}

func (r *builderRepository) Query(_ context.Context, options ...QueryOption) ([]*struct{}, error) {
	r.queryOptions = options
	return []*struct{}{{}}, nil
}

func (r *builderRepository) QueryOne(_ context.Context, options ...QueryOption) (*struct{}, error) {
	r.queryOneOpts = options
	return &struct{}{}, nil
}

func (r *builderRepository) Count(_ context.Context, options ...QueryOption) (int64, error) {
	r.countOptions = options
	return 7, nil
}

func TestQueryBuilderExecutesQueriesThroughRepository(t *testing.T) {
	ctx := context.Background()
	repo := &builderRepository{}
	builder := NewQueryBuilder[struct{}]().
		Where("active", OpEqual, true).
		OrderBy("name", OrderAsc).
		Limit(10).
		Offset(5).
		Select("id", "name").
		Join(JoinInner, "teams", "teams.id = users.team_id").
		GroupBy("team_id").
		Having("COUNT(*)", OpGreaterThan, 1).
		Distinct().
		Lock(LockShared).
		Preload("Team")

	query := builder.Build()
	if len(query.Conditions) != 1 || len(query.Orders) != 1 || query.Limit == nil || *query.Limit != 10 || query.Offset == nil || *query.Offset != 5 ||
		len(query.Fields) != 2 || len(query.Joins) != 1 || len(query.Groups) != 1 || len(query.Having) != 1 || !query.Distinct || query.Lock != LockShared || len(query.Preloads) != 1 {
		t.Fatalf("built query lost options: %#v", query)
	}
	if rows, err := builder.Execute(ctx, repo); err != nil || len(rows) != 1 || len(repo.queryOptions) < 10 {
		t.Fatalf("Execute rows=%v options=%d err=%v", rows, len(repo.queryOptions), err)
	}
	if _, err := builder.ExecuteOne(ctx, repo); err != nil || len(repo.queryOneOpts) < 10 {
		t.Fatalf("ExecuteOne options=%d err=%v", len(repo.queryOneOpts), err)
	}
	if count, err := builder.Count(ctx, repo); err != nil || count != 7 || len(repo.countOptions) != 4 {
		t.Fatalf("Count = %d options=%d err=%v", count, len(repo.countOptions), err)
	}
}
