package orm

import (
	"fmt"
	"reflect"
	"strings"
)

type predicateKind int

const (
	predicateEmpty predicateKind = iota
	predicateSimple
	predicateRaw
	predicateComposite
	predicateSubquery
)

// Predicate is the single currency of the query DSL. String constructors
// (orm.Eq) and generated field descriptors (UserFields.Active.Eq) both build
// one, so there is exactly one Where signature and one SQL compiler.
//
// Predicates stay structured until compile time because quoting and
// placeholder numbering both depend on the dialect, which is not known when
// the predicate is constructed.
type Predicate struct {
	kind  predicateKind
	col   string
	op    string
	args  []any
	raw   string
	logic string
	parts []Predicate

	// sub is the query under IN, NOT IN, EXISTS or NOT EXISTS, and wrapped
	// puts it in a derived table for MySQL. See subquery.go.
	sub     *subquery
	wrapped bool
}

// RawPredicate embeds literal SQL. Placeholders are written as ? and are
// renumbered per dialect; identifiers are passed through untouched.
func RawPredicate(sql string, args ...any) Predicate {
	return Predicate{kind: predicateRaw, raw: sql, args: append([]any(nil), args...)}
}

func simplePredicate(column, operator string, args ...any) Predicate {
	return Predicate{kind: predicateSimple, col: column, op: operator, args: args}
}

// IsZero reports whether the predicate would contribute no SQL.
func (p Predicate) IsZero() bool { return p.kind == predicateEmpty }

func (p Predicate) And(other Predicate) Predicate { return combine("AND", p, other) }
func (p Predicate) Or(other Predicate) Predicate  { return combine("OR", p, other) }

func combine(logic string, predicates ...Predicate) Predicate {
	parts := make([]Predicate, 0, len(predicates))
	for _, predicate := range predicates {
		if !predicate.IsZero() {
			parts = append(parts, predicate)
		}
	}
	switch len(parts) {
	case 0:
		return Predicate{}
	case 1:
		return parts[0]
	}
	return Predicate{kind: predicateComposite, logic: logic, parts: parts}
}

// And groups predicates with AND. Or groups them with OR.
func And(predicates ...Predicate) Predicate { return combine("AND", predicates...) }
func Or(predicates ...Predicate) Predicate  { return combine("OR", predicates...) }

// Not negates a predicate.
func Not(predicate Predicate) Predicate {
	if predicate.IsZero() {
		return predicate
	}
	return Predicate{kind: predicateComposite, logic: "NOT", parts: []Predicate{predicate}}
}

// String-based constructors. These take a column name and are the path the
// GPA adapter uses, since GPA delivers column names as runtime strings.
func Eq(column string, value any) Predicate  { return simplePredicate(column, "=", value) }
func Ne(column string, value any) Predicate  { return simplePredicate(column, "<>", value) }
func Gt(column string, value any) Predicate  { return simplePredicate(column, ">", value) }
func Gte(column string, value any) Predicate { return simplePredicate(column, ">=", value) }
func Lt(column string, value any) Predicate  { return simplePredicate(column, "<", value) }
func Lte(column string, value any) Predicate { return simplePredicate(column, "<=", value) }

// ColEq compares two columns. Use it for a join condition rather than binding
// one column name as a value.
func ColEq(left, right string) Predicate { return simplePredicate(left, "COLUMN =", right) }

// ColNe compares two columns for inequality.
func ColNe(left, right string) Predicate { return simplePredicate(left, "COLUMN <>", right) }

func ColGt(left, right string) Predicate  { return simplePredicate(left, "COLUMN >", right) }
func ColGte(left, right string) Predicate { return simplePredicate(left, "COLUMN >=", right) }
func ColLt(left, right string) Predicate  { return simplePredicate(left, "COLUMN <", right) }
func ColLte(left, right string) Predicate { return simplePredicate(left, "COLUMN <=", right) }

// SQLExpr is a trusted SQL expression used as a projection or update value.
// Keep user input in Args and never interpolate it into SQL.
type SQLExpr struct {
	SQL  string
	Args []any

	// sub, alias and err are set by Sub and As; see subquery.go. inserted
	// is set by Inserted and Added, and added by Added; see
	// upsert_batch.go.
	sub      *subquery
	alias    string
	err      error
	inserted string
	added    bool
}

// Expr constructs a SQL expression with optional bound arguments. Placeholders
// use ? and are renumbered for the active dialect. In an upsert's
// assignment an orm.Inserted or orm.Added argument is written in place of
// its ? rather than bound; any other expression as an argument is refused.
func Expr(sql string, args ...any) SQLExpr {
	return SQLExpr{SQL: sql, Args: append([]any(nil), args...)}
}

func Like(column string, pattern string) Predicate {
	return simplePredicate(column, "LIKE", pattern)
}

func NotLike(column string, pattern string) Predicate {
	return simplePredicate(column, "NOT LIKE", pattern)
}

// In matches column against a list. The values may be given one by one, or
// as a single slice: orm.In("id", ids) with ids a []string reads as the list
// it looks like, rather than as one value the driver cannot bind.
func In(column string, values ...any) Predicate {
	return simplePredicate(column, "IN", spreadSlice(values)...)
}

// NotIn is In's opposite, and takes its values the same way.
func NotIn(column string, values ...any) Predicate {
	return simplePredicate(column, "NOT IN", spreadSlice(values)...)
}

// spreadSlice turns a lone slice argument into its elements. A []byte stays
// one value: it is a binary column's value, not a list.
func spreadSlice(values []any) []any {
	if len(values) != 1 || values[0] == nil {
		return values
	}
	list := reflect.ValueOf(values[0])
	if list.Kind() != reflect.Slice || list.Type().Elem().Kind() == reflect.Uint8 {
		return values
	}
	spread := make([]any, list.Len())
	for i := range spread {
		spread[i] = list.Index(i).Interface()
	}
	return spread
}

func IsNull(column string) Predicate    { return simplePredicate(column, "IS NULL") }
func IsNotNull(column string) Predicate { return simplePredicate(column, "IS NOT NULL") }

func Between(column string, low, high any) Predicate {
	return simplePredicate(column, "BETWEEN", low, high)
}

// Field is a model field descriptor. The Value type parameter prevents
// comparing, say, a bool column against a string. Descriptors are ordinary Go
// values: hand-write them now, generate them later.
type Field[Model, Value any] struct {
	column string
}

func NewField[Model, Value any](column string) Field[Model, Value] {
	return Field[Model, Value]{column: column}
}

// Column returns the underlying column name.
func (f Field[Model, Value]) Column() string { return f.column }

func (f Field[Model, Value]) Eq(value Value) Predicate  { return Eq(f.column, value) }
func (f Field[Model, Value]) Ne(value Value) Predicate  { return Ne(f.column, value) }
func (f Field[Model, Value]) Gt(value Value) Predicate  { return Gt(f.column, value) }
func (f Field[Model, Value]) Gte(value Value) Predicate { return Gte(f.column, value) }
func (f Field[Model, Value]) Lt(value Value) Predicate  { return Lt(f.column, value) }
func (f Field[Model, Value]) Lte(value Value) Predicate { return Lte(f.column, value) }

func (f Field[Model, Value]) In(values ...Value) Predicate {
	return In(f.column, toAnySlice(values)...)
}

func (f Field[Model, Value]) NotIn(values ...Value) Predicate {
	return NotIn(f.column, toAnySlice(values)...)
}

func (f Field[Model, Value]) Between(low, high Value) Predicate {
	return Between(f.column, low, high)
}

func (f Field[Model, Value]) IsNull() Predicate    { return IsNull(f.column) }
func (f Field[Model, Value]) IsNotNull() Predicate { return IsNotNull(f.column) }

func (f Field[Model, Value]) Asc() Ordering  { return Asc(f.column) }
func (f Field[Model, Value]) Desc() Ordering { return Desc(f.column) }

func toAnySlice[Value any](values []Value) []any {
	result := make([]any, len(values))
	for i, value := range values {
		result[i] = value
	}
	return result
}

// Ordering is one ORDER BY term.
type Ordering struct {
	column    string
	direction string
	raw       string
	args      []any
}

func Asc(column string) Ordering  { return Ordering{column: column, direction: "ASC"} }
func Desc(column string) Ordering { return Ordering{column: column, direction: "DESC"} }

// RawOrdering embeds literal ORDER BY SQL, for expressions the builder cannot
// express (COALESCE, CASE, NULLS LAST), with optional bound arguments:
//
//	q.OrderBy(orm.RawOrdering("(slug = ?) DESC", slug), orm.Asc("name"))
//
// Given arguments, its ? placeholders are numbered for the dialect after
// every argument before the ORDER BY and before the LIMIT's, as a
// RawPredicate's are, in a subquery and a paginated query too. Given none,
// the SQL is written as it is, ? included — so an ordering on PostgreSQL's
// jsonb ? operator reads as it always did.
func RawOrdering(sql string, args ...any) Ordering {
	return Ordering{raw: sql, args: append([]any(nil), args...)}
}

func (o Ordering) compile(dialect Dialect, next *int) (string, []any) {
	if o.raw != "" {
		if len(o.args) == 0 {
			return o.raw, nil
		}
		return expandPlaceholders(dialect, o.raw, next), append([]any(nil), o.args...)
	}
	if o.column == "" {
		return "", nil
	}
	return quoteColumn(dialect, o.column) + " " + o.direction, nil
}

func (p Predicate) compile(dialect Dialect, next *int) (string, []any) {
	switch p.kind {
	case predicateEmpty:
		return "", nil

	case predicateRaw:
		return expandPlaceholders(dialect, p.raw, next), append([]any(nil), p.args...)

	case predicateSimple:
		return p.compileSimple(dialect, next)

	case predicateSubquery:
		return p.compileSubquery(dialect, next)

	case predicateComposite:
		if p.logic == "NOT" {
			inner, args := p.parts[0].compile(dialect, next)
			return "NOT (" + inner + ")", args
		}
		compiled := make([]string, 0, len(p.parts))
		args := make([]any, 0, len(p.parts))
		for _, part := range p.parts {
			sql, partArgs := part.compile(dialect, next)
			if sql == "" {
				continue
			}
			compiled = append(compiled, "("+sql+")")
			args = append(args, partArgs...)
		}
		return strings.Join(compiled, " "+p.logic+" "), args
	}
	return "", nil
}

func (p Predicate) compileSimple(dialect Dialect, next *int) (string, []any) {
	column := quoteColumn(dialect, p.col)
	if strings.HasPrefix(p.op, "COLUMN ") && len(p.args) == 1 {
		return column + " " + strings.TrimPrefix(p.op, "COLUMN ") + " " + quoteColumn(dialect, p.args[0].(string)), nil
	}

	switch p.op {
	case "IS NULL", "IS NOT NULL":
		return column + " " + p.op, nil

	case "IN", "NOT IN":
		if len(p.args) == 0 {
			// An empty IN list matches nothing; an empty NOT IN matches all.
			if p.op == "IN" {
				return "1 = 0", nil
			}
			return "1 = 1", nil
		}
		placeholders := make([]string, len(p.args))
		for i := range p.args {
			placeholders[i] = nextPlaceholder(dialect, next)
		}
		return column + " " + p.op + " (" + strings.Join(placeholders, ", ") + ")", append([]any(nil), p.args...)

	case "BETWEEN":
		low := nextPlaceholder(dialect, next)
		high := nextPlaceholder(dialect, next)
		return column + " BETWEEN " + low + " AND " + high, append([]any(nil), p.args...)
	}

	if expression, ok := comparedExpression(p); ok {
		// orm.Eq("price", orm.Sub(q)): the subquery, or any expression, is
		// written in place, with its arguments numbered where it stands.
		expression.alias = ""
		return column + " " + p.op + " " + compared(expression, dialect, next, p.wrapped), append([]any(nil), expression.bound()...)
	}
	return column + " " + p.op + " " + nextPlaceholder(dialect, next), append([]any(nil), p.args...)
}

// comparedExpression is the expression a comparison's right-hand side is —
// orm.Sub(q) or orm.Expr(…) — when it is one rather than a value.
func comparedExpression(p Predicate) (SQLExpr, bool) {
	if p.kind != predicateSimple || len(p.args) != 1 || strings.HasPrefix(p.op, "COLUMN ") {
		return SQLExpr{}, false
	}
	switch p.op {
	case "IN", "NOT IN", "BETWEEN", "IS NULL", "IS NOT NULL":
		return SQLExpr{}, false
	}
	expression, ok := p.args[0].(SQLExpr)
	return expression, ok
}

// compared writes a comparison's right-hand expression in parentheses, so it
// is compared whole: orm.Ne("a", orm.Expr("b AND c")) is "a" <> (b AND c),
// not ("a" <> b) AND c. A subquery brings its own.
func compared(expression SQLExpr, dialect Dialect, next *int, wrapped bool) string {
	sql := expression.render(dialect, next, wrapped)
	if expression.sub != nil {
		return sql
	}
	return "(" + sql + ")"
}

func nextPlaceholder(dialect Dialect, next *int) string {
	*next++
	return dialect.Placeholder(*next)
}

// expandPlaceholders renumbers ? markers in user-supplied SQL so raw
// predicates compose with built ones under $N dialects.
func expandPlaceholders(dialect Dialect, sql string, next *int) string {
	if !strings.Contains(sql, "?") {
		return sql
	}
	var builder strings.Builder
	for _, char := range sql {
		if char == '?' {
			builder.WriteString(nextPlaceholder(dialect, next))
			continue
		}
		builder.WriteRune(char)
	}
	return builder.String()
}

// checkColumn reports a name that is not a column: the builder's string
// arguments are identifiers — "email", "users.email" — and are quoted, never
// written into the SQL as they are. An expression goes through the methods
// that take one.
func checkColumn(column, use string) error {
	if isIdentifierPath(column) {
		return nil
	}
	return fmt.Errorf("%w: %s takes a column, and %q is not one; write an expression with %s",
		ErrInvalidIdentifier, use, column, expressionHint(use))
}

func expressionHint(use string) string {
	switch use {
	case "Select":
		return `SelectExpr(orm.Expr("…"))`
	case "GroupBy":
		return `GroupByExpr(orm.Expr("…"))`
	case "Asc", "Desc":
		return `orm.RawOrdering("…")`
	case "UpdateAll":
		return "a column name as the key and orm.Expr as the value"
	case "Pluck", "Sum", "Avg", "Min", "Max":
		return `SelectExpr(orm.Expr("…")) and As`
	}
	return `orm.RawPredicate("… = ?", value)`
}

// selectedColumn quotes a Select argument: a column, a column renamed with
// AS — "users.email AS contact" — whose parts are both identifiers, every
// column — "*" — or every column of one table — "users.*", "f.*" for an
// alias — with the table quoted and the star left bare. A star is a Select
// argument only: nowhere else does "every column" mean anything.
func selectedColumn(dialect Dialect, column string) (string, error) {
	if column == "*" {
		return column, nil
	}
	if table, ok := strings.CutSuffix(column, ".*"); ok && isIdentifierPath(table) {
		return quoteColumn(dialect, table) + ".*", nil
	}
	fields := strings.Fields(column)
	if len(fields) == 3 && strings.EqualFold(fields[1], "AS") && isIdentifierPath(fields[0]) && isIdentifierPath(fields[2]) &&
		!strings.Contains(fields[2], ".") {
		return quoteColumn(dialect, fields[0]) + " AS " + dialect.Quote(fields[2]), nil
	}
	if err := checkColumn(column, "Select"); err != nil {
		return "", err
	}
	return quoteColumn(dialect, column), nil
}

// columnsErr is the first name among a predicate tree's columns that is not
// a column.
func columnsErr(predicates []Predicate) error {
	for _, predicate := range predicates {
		switch predicate.kind {
		case predicateSimple:
			if err := checkColumn(predicate.col, "a predicate"); err != nil {
				return err
			}
			if strings.HasPrefix(predicate.op, "COLUMN ") && len(predicate.args) == 1 {
				if right, ok := predicate.args[0].(string); !ok || !isIdentifierPath(right) {
					return checkColumn(fmt.Sprint(predicate.args[0]), "a column comparison")
				}
			}
		case predicateSubquery:
			if predicate.col != "" {
				if err := checkColumn(predicate.col, "a predicate"); err != nil {
					return err
				}
			}
		}
		if err := columnsErr(predicate.parts); err != nil {
			return err
		}
	}
	return nil
}

// quoteColumn quotes each part of an identifier path — "users"."email" —
// and returns anything else as it is. It does not check: a builder's
// argument reaches it only after checkColumn or selectedColumn has accepted
// it, and the pass-through is for the empty name and COUNT's "*".
func quoteColumn(dialect Dialect, column string) string {
	if column == "" || column == "*" || !isIdentifierPath(column) {
		return column
	}
	parts := strings.Split(column, ".")
	for i, part := range parts {
		parts[i] = dialect.Quote(part)
	}
	return strings.Join(parts, ".")
}

// isIdentifierPath reports whether value is one or more identifiers joined
// by dots — "email", "users.email", "public.users.email" — each of letters,
// digits and underscores and not starting with a digit.
func isIdentifierPath(value string) bool {
	if value == "" {
		return false
	}
	for _, segment := range strings.Split(value, ".") {
		if segment == "" {
			return false
		}
		for i, char := range segment {
			switch {
			case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char == '_':
			case char >= '0' && char <= '9' && i > 0:
			default:
				return false
			}
		}
	}
	return true
}
