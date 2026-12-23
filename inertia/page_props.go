package inertia

import (
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/romsar/gonertia/v3"
	"lemmego.org/app"
)

// A page's props are a JSON object, and everything the protocol does with
// them — merging the shared props under them, a partial reload's only and
// except, the deferred, optional, always, once, merge and scroll wrappers —
// works one top-level key at a time. A map has those keys already. A struct
// has them in its json tags, so pageProps reads them out with the rules
// encoding/json uses to write the same struct, and each field's value goes
// on exactly as the same value under that key in a map would.
//
// It never marshals the page to find its keys, which is what keeps a lazy
// field lazy: a func or an Optional held by a field reaches the protocol
// unevaluated, and a partial reload that leaves its key out never calls it.
// The keys are worked out once per type (see planFor), not per request.

// pageProps turns what a handler passed as a page's props into the map the
// protocol sends. props is a map with string keys, a struct or a pointer to
// one; nil, a nil map and a nil pointer are a page with no props of its own.
func pageProps(props any) (gonertia.Props, error) {
	switch p := props.(type) {
	case map[string]any:
		return toGonertiaProps(p), nil
	case app.M:
		return toGonertiaProps(p), nil
	}
	m, err := propsMap(props, toGonertiaProp)
	return gonertia.Props(m), err
}

// keepProp is the conversion that leaves a value as it was given.
func keepProp(v any) any { return v }

// propsMap reads the top-level props out of a map, a struct or a pointer to
// one, passing each value through convert.
func propsMap(props any, convert func(any) any) (map[string]any, error) {
	if props == nil {
		return map[string]any{}, nil
	}

	v := reflect.ValueOf(props)
	t := v.Type()
	if t.Kind() == reflect.Pointer && v.IsNil() {
		return map[string]any{}, nil
	}
	// A type that writes its own JSON decides its own keys, so they are read
	// from what it writes. Its values arrive already encoded, which is the
	// one thing a struct gives up by marshalling itself: no field of it can
	// be lazy, because MarshalJSON has evaluated them all.
	if t.Implements(jsonMarshalerType) {
		return marshaledProps(props)
	}
	if t.Implements(textMarshalerType) {
		return nil, fmt.Errorf("inertia: page props of type %s encode as a JSON string, not an object", t)
	}

	switch t.Kind() {
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return nil, fmt.Errorf("inertia: page props of type %s: a map's keys must be strings", t)
		}
		out := make(map[string]any, v.Len())
		for iter := v.MapRange(); iter.Next(); {
			out[iter.Key().String()] = convert(iter.Value().Interface())
		}
		return out, nil
	case reflect.Pointer:
		if t.Elem().Kind() != reflect.Struct {
			return nil, fmt.Errorf("inertia: page props of type %s: want a map with string keys, a struct or a pointer to a struct", t)
		}
		v = v.Elem()
	case reflect.Struct:
	default:
		return nil, fmt.Errorf("inertia: page props of type %s: want a map with string keys, a struct or a pointer to a struct", t)
	}

	return planFor(v.Type()).collect(v, convert)
}

var (
	jsonMarshalerType = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
	isZeroerType      = reflect.TypeFor[interface{ IsZero() bool }]()
)

// marshaledProps reads the keys of a value that marshals itself. Each value is
// kept as the bytes it wrote, so the page carries them as they were.
func marshaledProps(props any) (map[string]any, error) {
	b, err := json.Marshal(props)
	if err != nil {
		return nil, fmt.Errorf("inertia: page props of type %T: %w", props, err)
	}
	if string(b) == "null" {
		return map[string]any{}, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return nil, fmt.Errorf("inertia: page props of type %T do not encode as a JSON object: %w", props, err)
	}
	out := make(map[string]any, len(fields))
	for k, raw := range fields {
		out[k] = raw
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// The per-type plan
// ---------------------------------------------------------------------------

// propsPlans holds one plan per struct type, built the first time a page is
// rendered with it. A request reads the fields the plan names and nothing
// else: no tag is parsed and no field is looked up by name after the first.
var propsPlans sync.Map // reflect.Type -> *propsPlan

func planFor(t reflect.Type) *propsPlan {
	if plan, ok := propsPlans.Load(t); ok {
		return plan.(*propsPlan)
	}
	plan, _ := propsPlans.LoadOrStore(t, buildPropsPlan(t))
	return plan.(*propsPlan)
}

type propsPlan struct {
	fields []propField
}

// propField is one top-level key: where its value is in the struct, and when
// encoding/json would leave it out.
type propField struct {
	name      string
	index     []int
	omitEmpty bool
	omitZero  bool
	isZero    func(reflect.Value) bool
	// quoted is a one-field struct carrying the field's type under a
	// `json:",string"` tag, for a field with the string option. The option
	// changes the value's encoding rather than its key, so the value is
	// written through encoding/json itself, which knows when it applies.
	quoted reflect.Type
	// isFunc is whether the field holds a func, which the protocol calls to
	// resolve the prop. An unset one is sent as null rather than called.
	isFunc bool
	// byAddr is whether only the field's pointer type marshals itself. A
	// page passed by pointer then sends the field through that method, as
	// encoding/json does for an addressable value; a page passed by value
	// cannot, and neither can encoding/json.
	byAddr bool
	// hidden is an embedded struct of an unexported type that a tag gives
	// a key of its own. Reflection cannot hand out its value, but it can
	// read the exported fields inside it, so it is sent as their object.
	hidden bool
}

// collect reads the plan's fields from v, passing each value through
// convert: the protocol's translation at the top level, nothing beneath it.
func (p *propsPlan) collect(v reflect.Value, convert func(any) any) (map[string]any, error) {
	out := make(map[string]any, len(p.fields))
fields:
	for i := range p.fields {
		f := &p.fields[i]
		fv := v
		for _, i := range f.index {
			if fv.Kind() == reflect.Pointer {
				// A field promoted through a nil embedded pointer is not
				// there to send, as encoding/json leaves it out.
				if fv.IsNil() {
					continue fields
				}
				fv = fv.Elem()
			}
			fv = fv.Field(i)
		}

		if f.omitEmpty && isEmptyValue(fv) {
			continue
		}
		if f.omitZero && (f.isZero == nil && fv.IsZero() || f.isZero != nil && f.isZero(fv)) {
			continue
		}

		switch {
		case f.hidden:
			if fv.Kind() == reflect.Pointer {
				if fv.IsNil() {
					out[f.name] = nil
					continue
				}
				fv = fv.Elem()
			}
			inner, err := planFor(fv.Type()).collect(fv, keepProp)
			if err != nil {
				return nil, err
			}
			out[f.name] = inner
		case f.byAddr && fv.CanAddr():
			out[f.name] = fv.Addr().Interface()
		case f.quoted != nil:
			raw, err := quotedValue(f.quoted, fv)
			if err != nil {
				return nil, fmt.Errorf("inertia: page prop %q: %w", f.name, err)
			}
			out[f.name] = raw
		case f.isFunc && fv.IsNil():
			out[f.name] = nil
		default:
			out[f.name] = convert(fv.Interface())
		}
	}
	return out, nil
}

func quotedValue(wrapper reflect.Type, fv reflect.Value) (json.RawMessage, error) {
	w := reflect.New(wrapper).Elem()
	w.Field(0).Set(fv)
	b, err := json.Marshal(w.Interface())
	if err != nil {
		return nil, err
	}
	// {"v":<value>}
	return json.RawMessage(b[len(`{"v":`) : len(b)-1]), nil
}

// buildPropsPlan finds a struct's top-level JSON keys by encoding/json's rules
// (those of both of its implementations, which agree on all of this):
// unexported fields and `json:"-"` are skipped, a tag names the key, an
// untagged embedded struct's fields are promoted, and of several fields with
// one name the shallowest wins, a tagged one over an untagged, and a tie
// between two at the same depth drops them all.
func buildPropsPlan(t reflect.Type) *propsPlan {
	type found struct {
		propField
		tagged bool
	}
	type embedded struct {
		typ   reflect.Type
		index []int
	}

	var fields []found
	current := []embedded{}
	next := []embedded{{typ: t}}
	var count, nextCount map[reflect.Type]int
	visited := map[reflect.Type]bool{}

	for len(next) > 0 {
		current, next = next, current[:0]
		count, nextCount = nextCount, map[reflect.Type]int{}

		for _, e := range current {
			if visited[e.typ] {
				continue
			}
			visited[e.typ] = true

			for i := 0; i < e.typ.NumField(); i++ {
				sf := e.typ.Field(i)
				if sf.Anonymous {
					et := sf.Type
					if et.Kind() == reflect.Pointer {
						et = et.Elem()
					}
					if !sf.IsExported() && et.Kind() != reflect.Struct {
						continue
					}
				} else if !sf.IsExported() {
					continue
				}
				tag := sf.Tag.Get("json")
				if tag == "-" {
					continue
				}
				name, opts, _ := strings.Cut(tag, ",")
				if name != "" {
					name = taggedName(sf, name)
				}
				index := make([]int, len(e.index)+1)
				copy(index, e.index)
				index[len(e.index)] = i

				ft := sf.Type
				if ft.Name() == "" && ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}

				if name != "" || !sf.Anonymous || ft.Kind() != reflect.Struct {
					tagged := name != ""
					if name == "" {
						name = sf.Name
					}
					f := found{tagged: tagged, propField: propField{
						name:      name,
						index:     index,
						omitEmpty: hasOption(opts, "omitempty"),
						omitZero:  hasOption(opts, "omitzero"),
						isFunc:    sf.Type.Kind() == reflect.Func,
						byAddr:    marshalsByAddr(sf.Type),
						hidden:    !sf.IsExported(),
					}}
					if f.hidden {
						// Nothing of it can be called, an IsZero or a
						// MarshalJSON included.
						f.byAddr = false
					}
					if hasOption(opts, "string") && quotable(ft.Kind()) {
						f.quoted = reflect.StructOf([]reflect.StructField{{
							Name: "V",
							Type: sf.Type,
							Tag:  `json:"v,string"`,
						}})
					}
					if f.omitZero && !f.hidden {
						f.isZero = zeroFunc(sf.Type)
					}
					fields = append(fields, f)
					if count[e.typ] > 1 {
						// Two instances of one embedded type at this depth:
						// a duplicate makes the tie below drop the name.
						fields = append(fields, fields[len(fields)-1])
					}
					continue
				}

				nextCount[ft]++
				if nextCount[ft] == 1 {
					next = append(next, embedded{typ: ft, index: index})
				}
			}
		}
	}

	slices.SortFunc(fields, func(a, b found) int {
		if c := strings.Compare(a.name, b.name); c != 0 {
			return c
		}
		if c := len(a.index) - len(b.index); c != 0 {
			return c
		}
		if a.tagged != b.tagged {
			if a.tagged {
				return -1
			}
			return 1
		}
		return slices.Compare(a.index, b.index)
	})

	plan := &propsPlan{}
	for i := 0; i < len(fields); {
		j := i + 1
		for j < len(fields) && fields[j].name == fields[i].name {
			j++
		}
		// The first is the dominant field, unless the second is as shallow
		// and as tagged as it: then Go's embedding rules make the name
		// ambiguous, and encoding/json sends neither.
		if j-i == 1 || len(fields[i].index) != len(fields[i+1].index) || fields[i].tagged != fields[i+1].tagged {
			plan.fields = append(plan.fields, fields[i].propField)
		}
		i = j
	}
	slices.SortFunc(plan.fields, func(a, b propField) int { return slices.Compare(a.index, b.index) })
	return plan
}

func marshalsByAddr(t reflect.Type) bool {
	if t.Kind() == reflect.Pointer || t.Kind() == reflect.Interface {
		return false
	}
	if t.Implements(jsonMarshalerType) || t.Implements(textMarshalerType) {
		return false
	}
	pt := reflect.PointerTo(t)
	return pt.Implements(jsonMarshalerType) || pt.Implements(textMarshalerType)
}

func hasOption(opts, name string) bool {
	for opts != "" {
		var opt string
		opt, opts, _ = strings.Cut(opts, ",")
		if opt == name {
			return true
		}
	}
	return false
}

func quotable(k reflect.Kind) bool {
	switch k {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64,
		reflect.String:
		return true
	}
	return false
}

// taggedName is the key a field's tag gives it, or "" when the tag names no
// key encoding/json will use, and the field keeps its Go name.
//
// What counts as a usable name is not stable across encoding/json's
// implementations — the one built on encoding/json/v2 takes the part of a
// malformed name before a reserved character, where the original ignored the
// name — so it is asked rather than reimplemented: a one-field struct with
// the same tag is marshalled, under two Go names. A key that follows the Go
// name is not a tagged one.
func taggedName(sf reflect.StructField, name string) string {
	probe := func(goName string) (string, bool) {
		t := reflect.StructOf([]reflect.StructField{{Name: goName, Type: reflect.TypeFor[int](), Tag: sf.Tag}})
		v := reflect.New(t).Elem()
		v.Field(0).SetInt(1)
		b, err := json.Marshal(v.Interface())
		if err != nil {
			return "", false
		}
		var keys map[string]json.RawMessage
		if json.Unmarshal(b, &keys) != nil || len(keys) != 1 {
			return "", false
		}
		for k := range keys {
			return k, true
		}
		return "", false
	}
	v, okV := probe("V")
	w, okW := probe("W")
	switch {
	case !okV || !okW:
		if isValidTag(name) {
			return name
		}
		return ""
	case v == "V" && w == "W":
		return ""
	}
	return v
}

// isValidTag is the original encoding/json's test of a tag name, for a tag
// the probe in taggedName cannot read.
func isValidTag(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		switch {
		case strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", c):
		case !unicode.IsLetter(c) && !unicode.IsDigit(c):
			return false
		}
	}
	return true
}

// isEmptyValue is what omitempty leaves out.
func isEmptyValue(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return v.Len() == 0
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64,
		reflect.Interface, reflect.Pointer:
		return v.IsZero()
	}
	return false
}

// zeroFunc is how omitzero asks a field whether it is zero: through its
// IsZero method when it has one, and otherwise reflect.Value.IsZero (nil).
func zeroFunc(t reflect.Type) func(reflect.Value) bool {
	type isZeroer = interface{ IsZero() bool }
	switch {
	case t.Kind() == reflect.Interface && t.Implements(isZeroerType):
		return func(v reflect.Value) bool {
			return v.IsNil() ||
				(v.Elem().Kind() == reflect.Pointer && v.Elem().IsNil()) ||
				v.Interface().(isZeroer).IsZero()
		}
	case t.Kind() == reflect.Pointer && t.Implements(isZeroerType):
		return func(v reflect.Value) bool {
			return v.IsNil() || v.Interface().(isZeroer).IsZero()
		}
	case t.Implements(isZeroerType):
		return func(v reflect.Value) bool {
			return v.Interface().(isZeroer).IsZero()
		}
	case reflect.PointerTo(t).Implements(isZeroerType):
		return func(v reflect.Value) bool {
			if !v.CanAddr() {
				v2 := reflect.New(v.Type()).Elem()
				v2.Set(v)
				v = v2
			}
			return v.Addr().Interface().(isZeroer).IsZero()
		}
	}
	return nil
}
