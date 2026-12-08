// Package typesense is the Typesense engine for lemmego/search.
package typesense

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"lemmego.org/search"
)

// Name is the name this engine registers under.
const Name = "typesense"

// Source describes one Typesense collection.
//
// Collection and every field name are application configuration, never
// request data. Visibility values are the exception: the engine renders them
// through a strict literal encoder before building a Typesense filter.
type Source struct {
	Collection string
	Label      string

	// Key is the document field holding the identifier. Empty means "id".
	Key string

	Title, Subtitle, URL string
	Snippet              []string
	QueryBy              []string

	// VectorField is an auto-embedding field used by SemanticSearch.
	VectorField string

	// Filter contains static Typesense filter expressions written by the
	// application. Request-derived filters are added separately and encoded.
	Filter []string

	OwnerAttribute, PublicAttribute string
	Filterable                      []string
	AtIndexTime                     bool
}

func (s Source) SourceName() string { return s.Collection }

func (s Source) SourceLabel() string {
	if s.Label != "" {
		return s.Label
	}
	return s.Collection
}

// Visibility reports the static rule this descriptor can enforce.
func (s Source) Visibility() search.Visibility {
	// A source's visibility contract is evaluated with the core's viewer
	// placeholder, not anonymously. Anonymous searches can correctly resolve
	// to no matches while the source still declares a tenant/owner rule.
	filter, _, err := s.filter(search.ViewerPlaceholder, nil)
	if err != nil {
		filter = ""
	}
	return search.Visibility{Filter: filter, AtIndexTime: s.AtIndexTime}
}

func (s Source) validate() error {
	if err := search.ValidKey(s.Collection); err != nil {
		return fmt.Errorf("typesense: invalid collection %q: %w", s.Collection, err)
	}
	fields := append([]string(nil), s.QueryBy...)
	fields = append(fields, s.Key, s.Title, s.Subtitle, s.URL, s.VectorField,
		s.OwnerAttribute, s.PublicAttribute)
	fields = append(fields, s.Snippet...)
	for _, field := range fields {
		if field == "" {
			continue
		}
		if err := search.ValidField(field); err != nil {
			return fmt.Errorf("typesense: invalid field %q: %w", field, err)
		}
	}
	for _, field := range s.Filterable {
		if err := search.ValidField(field); err != nil {
			return fmt.Errorf("typesense: invalid Filterable field %q: %w", field, err)
		}
	}
	if len(s.QueryBy) == 0 {
		return fmt.Errorf("typesense: collection %q needs at least one QueryBy field", s.Collection)
	}
	for _, field := range s.QueryBy {
		if strings.TrimSpace(field) != field {
			return fmt.Errorf("typesense: QueryBy field %q has surrounding whitespace", field)
		}
	}
	if s.Key != "" && s.Key != "id" {
		return fmt.Errorf("typesense: document keys must use the Typesense id field, got %q", s.Key)
	}
	return nil
}

// filter renders a visibility rule and validated request filters.
// The bool result means the caller is an anonymous viewer of an owner-only
// source, which must return no documents without querying the collection.
func (s Source) filter(viewer any, requested []search.Filter) (string, bool, error) {
	conjuncts := make([]string, 0, len(s.Filter)+len(requested)+1)
	for _, clause := range s.Filter {
		if clause = strings.TrimSpace(clause); clause != "" {
			conjuncts = append(conjuncts, "("+clause+")")
		}
	}

	if s.OwnerAttribute != "" {
		if viewer == nil {
			if s.PublicAttribute == "" {
				return "", true, nil
			}
			conjuncts = append(conjuncts, "("+s.PublicAttribute+":=true)")
		} else {
			value, err := literal(viewer)
			if err != nil {
				return "", false, err
			}
			owner := s.OwnerAttribute + ":=" + value
			if s.PublicAttribute != "" {
				owner = "(" + s.PublicAttribute + ":=true || " + owner + ")"
			}
			conjuncts = append(conjuncts, owner)
		}
	} else if s.PublicAttribute != "" {
		conjuncts = append(conjuncts, "("+s.PublicAttribute+":=true)")
	}

	for _, filter := range requested {
		clause, err := s.clause(filter)
		if err != nil {
			return "", false, err
		}
		conjuncts = append(conjuncts, clause)
	}
	if len(conjuncts) == 0 && !s.AtIndexTime {
		return "", false, fmt.Errorf("%w: %q composed an empty filter",
			search.ErrVisibilityUnenforceable, s.Collection)
	}
	return strings.Join(conjuncts, " && "), false, nil
}

func (s Source) clause(filter search.Filter) (string, error) {
	if err := filter.Validate(); err != nil {
		return "", err
	}
	if !slices.Contains(s.Filterable, filter.Field) {
		return "", fmt.Errorf("%w: %q is not in %q's Filterable fields",
			search.ErrBadFilter, filter.Field, s.Collection)
	}

	op := map[search.FilterOp]string{
		search.OpEq: ":=", search.OpNe: ":!=", search.OpLt: ":<",
		search.OpLte: ":<=", search.OpGt: ":>", search.OpGte: ":>=",
		search.OpIn: ":=", search.OpNotIn: ":!=",
	}[filter.Op]
	values := make([]string, 0, len(filter.Values))
	for _, value := range filter.Values {
		encoded, err := literal(value)
		if err != nil {
			return "", err
		}
		values = append(values, encoded)
	}
	if filter.Op == search.OpIn || filter.Op == search.OpNotIn {
		return filter.Field + op + "[" + strings.Join(values, ", ") + "]", nil
	}
	return filter.Field + op + values[0], nil
}

// literal renders the only request-derived values that may enter filter_by.
// Typesense uses backticks for strings with special characters; rejecting an
// embedded delimiter and backslash avoids depending on undocumented escape
// rules that could reopen the filter expression.
func literal(value any) (string, error) {
	switch v := value.(type) {
	case bool:
		return strconv.FormatBool(v), nil
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32), nil
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	case int:
		return strconv.Itoa(v), nil
	case int8:
		return strconv.FormatInt(int64(v), 10), nil
	case int16:
		return strconv.FormatInt(int64(v), 10), nil
	case int32:
		return strconv.FormatInt(int64(v), 10), nil
	case int64:
		return strconv.FormatInt(v, 10), nil
	case uint:
		return strconv.FormatUint(uint64(v), 10), nil
	case uint8:
		return strconv.FormatUint(uint64(v), 10), nil
	case uint16:
		return strconv.FormatUint(uint64(v), 10), nil
	case uint32:
		return strconv.FormatUint(uint64(v), 10), nil
	case uint64:
		return strconv.FormatUint(v, 10), nil
	case string:
		return stringLiteral(v)
	case []byte:
		return stringLiteral(string(v))
	default:
		return "", fmt.Errorf("%w: got %T", search.ErrBadViewer, value)
	}
}

func stringLiteral(value string) (string, error) {
	for _, r := range value {
		if r == '`' || r == '\\' || unicode.IsControl(r) {
			return "", fmt.Errorf("typesense: filter string contains unsupported character %q", r)
		}
	}
	return "`" + value + "`", nil
}
