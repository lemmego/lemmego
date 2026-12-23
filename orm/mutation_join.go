package orm

import (
	"fmt"
	"reflect"
	"strings"
)

// A bulk write with joins is compiled in each database's own form:
//
//	MySQL, MariaDB   UPDATE a JOIN b ON … SET … WHERE …    DELETE a FROM a JOIN b ON … WHERE …
//	PostgreSQL       UPDATE a SET … FROM b WHERE on AND …  DELETE FROM a USING b WHERE on AND …
//	SQLite, libSQL   UPDATE a SET … FROM b WHERE on AND …  DELETE FROM a WHERE rowid IN (SELECT a.rowid FROM a JOIN b …)
//
// PostgreSQL's and SQLite's FROM and USING lists are inner joins, so a
// LeftJoin is refused there. MySQL takes no ORDER BY or LIMIT on a
// multi-table UPDATE or DELETE, so a joined one with either is refused; on
// the others a Limit picks its rows by key through the same joins.

// joinedScope checks what every joined mutation needs and returns its
// predicates, prepared for the target table.
func (q *Query[T]) joinedScope(operation string, innerOnly bool) ([]Predicate, error) {
	switch {
	case len(q.groups) > 0 || len(q.having) > 0:
		return nil, fmt.Errorf("orm: %s cannot apply GroupBy or Having", operation)
	case q.offset > 0:
		return nil, fmt.Errorf("orm: %s cannot skip rows; Offset is not applied to a mutation", operation)
	case q.from != nil:
		return nil, fmt.Errorf("orm: %s cannot change a derived table; FromSub is for reads", operation)
	case q.alias != "":
		return nil, fmt.Errorf("orm: %s does not take an Alias; name the table itself", operation)
	case mysqlFamily(q.dialect) && (q.limit > 0 || len(q.orders) > 0):
		return nil, fmt.Errorf("orm: MySQL cannot order or limit an %s with a join", operation)
	}
	if innerOnly {
		for _, join := range q.joins {
			if join.kind != "INNER" {
				return nil, fmt.Errorf("orm: %s on %s joins with inner joins only; a %s JOIN cannot be expressed",
					operation, q.dialect.Name(), join.kind)
			}
		}
	}
	if err := q.constructionErr(); err != nil {
		return nil, err
	}
	return forMutationOf(q.dialect, q.table, q.scopedPredicates())
}

// joinSQL renders the JOIN clauses as a SELECT has them.
func (q *Query[T]) joinSQL(next *int) (string, []any) {
	var builder strings.Builder
	var args []any
	for _, join := range q.joins {
		builder.WriteString(" " + join.kind + " JOIN " + q.dialect.Quote(join.table))
		if join.alias != "" {
			builder.WriteString(" AS " + q.dialect.Quote(join.alias))
		}
		if !join.on.IsZero() {
			condition, conditionArgs := join.on.compile(q.dialect, next)
			builder.WriteString(" ON " + condition)
			args = append(args, conditionArgs...)
		}
	}
	return builder.String(), args
}

// fromList renders the joined tables as PostgreSQL's FROM or USING list, and
// their ON conditions as predicates for the WHERE.
func (q *Query[T]) fromList() (string, []Predicate) {
	tables := make([]string, len(q.joins))
	conditions := make([]Predicate, 0, len(q.joins))
	for i, join := range q.joins {
		tables[i] = q.dialect.Quote(join.table)
		if join.alias != "" {
			tables[i] += " AS " + q.dialect.Quote(join.alias)
		}
		if !join.on.IsZero() {
			conditions = append(conditions, join.on)
		}
	}
	return strings.Join(tables, ", "), conditions
}

// limitedKeys renders "AND key IN (SELECT table.key … JOIN … WHERE …
// ORDER BY … LIMIT n)", which picks a limited joined mutation's rows, or ""
// when there is no limit. keys are the target's key columns; rowid serves
// SQLite.
func (q *Query[T]) limitedKeys(keys []string, next *int) (string, []any, error) {
	if q.limit <= 0 {
		return "", nil, nil
	}
	qualified := make([]string, len(keys))
	plain := make([]string, len(keys))
	for i, key := range keys {
		qualified[i] = q.dialect.Quote(q.table) + "." + q.dialect.Quote(key)
		plain[i] = q.dialect.Quote(key)
	}
	inner := q.clone()
	inner.columns, inner.selectExprs, inner.lock = nil, nil, RowLock{}
	sub, args, err := inner.buildSelectAt(strings.Join(qualified, ", "), next)
	if err != nil {
		return "", nil, err
	}
	target := strings.Join(qualified, ", ")
	if len(keys) > 1 {
		target = "(" + target + ")"
	}
	return " AND " + target + " IN (" + sub + ")", args, nil
}

func (q *Query[T]) keyColumns(operation string) ([]string, error) {
	info, err := modelInfoFor(reflect.TypeFor[T]())
	if err != nil {
		return nil, err
	}
	if len(info.PrimaryKeys) == 0 {
		return nil, fmt.Errorf("orm: a Limit on %s addresses rows by primary key, and %s has none", operation, info.Type)
	}
	keys := make([]string, len(info.PrimaryKeys))
	for i, key := range info.PrimaryKeys {
		keys[i] = key.Column
	}
	return keys, nil
}

func (q *Query[T]) joinedUpdateSQL(values map[string]any) (string, []any, error) {
	if mysqlFamily(q.dialect) {
		predicates, err := q.joinedScope("UpdateAll", false)
		if err != nil {
			return "", nil, err
		}
		next := 0
		joins, args := q.joinSQL(&next)
		sets, setArgs, err := q.setClause(values, &next, true)
		if err != nil {
			return "", nil, err
		}
		where, whereArgs := compileConjunction(predicates, q.dialect, &next)
		args = append(append(args, setArgs...), whereArgs...)
		return "UPDATE " + q.dialect.Quote(q.table) + joins + " SET " + sets + " WHERE " + where, args, nil
	}

	predicates, err := q.joinedScope("UpdateAll", true)
	if err != nil {
		return "", nil, err
	}
	for column := range values {
		if table, _, qualified := strings.Cut(column, "."); qualified && !strings.EqualFold(table, q.table) {
			return "", nil, fmt.Errorf("orm: UpdateAll sets %s's columns, not %s", q.table, column)
		}
	}
	unqualified := make(map[string]any, len(values))
	for column, value := range values {
		_, name, qualified := strings.Cut(column, ".")
		if !qualified {
			name = column
		}
		unqualified[name] = value
	}
	next := 0
	sets, args, err := q.setClause(unqualified, &next, false)
	if err != nil {
		return "", nil, err
	}
	from, conditions := q.fromList()
	where, whereArgs := compileConjunction(append(conditions, predicates...), q.dialect, &next)
	args = append(args, whereArgs...)
	query := "UPDATE " + q.dialect.Quote(q.table) + " SET " + sets + " FROM " + from + " WHERE " + where
	if q.limit > 0 {
		keys, err := q.keyColumns("UpdateAll")
		if err != nil {
			return "", nil, err
		}
		limited, limitArgs, err := q.limitedKeys(keys, &next)
		if err != nil {
			return "", nil, err
		}
		query += limited
		args = append(args, limitArgs...)
	}
	return query, args, nil
}

func (q *Query[T]) joinedDeleteSQL() (string, []any, error) {
	_, sqliteFamily := q.dialect.(interface{ isSQLiteFamily() })
	switch {
	case mysqlFamily(q.dialect):
		predicates, err := q.joinedScope("DeleteAll", false)
		if err != nil {
			return "", nil, err
		}
		next := 0
		joins, args := q.joinSQL(&next)
		where, whereArgs := compileConjunction(predicates, q.dialect, &next)
		table := q.dialect.Quote(q.table)
		return "DELETE " + table + " FROM " + table + joins + " WHERE " + where, append(args, whereArgs...), nil

	case sqliteFamily:
		// SQLite has no DELETE … USING; the rows are picked by rowid through
		// the joins, which takes any join and a limit alike.
		if _, err := q.joinedScope("DeleteAll", false); err != nil {
			return "", nil, err
		}
		inner := q.clone()
		inner.columns, inner.selectExprs, inner.lock = nil, nil, RowLock{}
		next := 0
		sub, args, err := inner.buildSelectAt(q.dialect.Quote(q.table)+".rowid", &next)
		if err != nil {
			return "", nil, err
		}
		return "DELETE FROM " + q.dialect.Quote(q.table) + " WHERE rowid IN (" + sub + ")", args, nil
	}

	predicates, err := q.joinedScope("DeleteAll", true)
	if err != nil {
		return "", nil, err
	}
	next := 0
	from, conditions := q.fromList()
	where, args := compileConjunction(append(conditions, predicates...), q.dialect, &next)
	query := "DELETE FROM " + q.dialect.Quote(q.table) + " USING " + from + " WHERE " + where
	if q.limit > 0 {
		keys, err := q.keyColumns("DeleteAll")
		if err != nil {
			return "", nil, err
		}
		limited, limitArgs, err := q.limitedKeys(keys, &next)
		if err != nil {
			return "", nil, err
		}
		query += limited
		args = append(args, limitArgs...)
	}
	return query, args, nil
}
