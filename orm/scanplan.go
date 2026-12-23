package orm

import (
	"database/sql"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
)

// A scanPlan is how one model type takes one result set's columns: for each
// column, which field receives it and through what kind of destination. It is
// built the first time a type meets a column list and reused for every query
// returning that list after, so a row costs only pointing destinations at its
// fields — no map lookup per column, no Implements check per field, and no
// allocation per field to carry a NULL.
//
// Every destination behaves as the per-row ones it replaces did:
//
//   - A pointer field, or one whose pointer is a sql.Scanner, is scanned
//     through its address, as database/sql would.
//   - A time.Time, *time.Time or sql.NullTime field goes through timeScanner,
//     which accepts the text SQLite hands back for some declared types.
//   - Any other field cannot hold a NULL, so database/sql would refuse one.
//     A NULL leaves it zero. A field of a built-in type (string, int64,
//     bool, []byte...) is converted by sql.Null[T], whose Scan is
//     database/sql's own conversion into *T — the conversion scanning into
//     a **T reached, with the same results and the same errors. A field of
//     any other type (type Status string, an array) is scanned into a **T
//     holder kept for the whole result set, as before but without a new
//     holder and closure per row.
type scanPlan struct {
	columns []string
	slots   []planSlot
	// firstUnknown is the first column no field maps, and firstUnreachable
	// the first column whose field cannot be set; -1 when there is none.
	// The first row reports them, as mapping each row used to.
	firstUnknown     int
	firstUnreachable int
	unreachable      error
}

type slotKind uint8

const (
	slotDiscard slotKind = iota // no field maps the column
	slotAddr                    // a pointer or sql.Scanner field, scanned through its address
	slotTime                    // through timeScanner
	slotPlain                   // a built-in type, through a plainField
	slotHolder                  // anything else, through a **T holder
)

type planSlot struct {
	kind  slotKind
	index []int
	// viaPointer is set when the path to the field crosses an embedded
	// pointer, which fieldByIndex allocates on the way.
	viaPointer bool
	typ        reflect.Type
	newPlain   func() plainScanner
}

// planSet is the plans one type has, one per column list it has been read
// with. Read without a lock; added to under one.
type planSet struct {
	mu    sync.Mutex
	plans atomic.Pointer[[]*scanPlan]
}

// maxPlansPerType bounds the column lists remembered for one type, so a
// query whose projection varies per call cannot grow the cache without
// limit. A list beyond it is planned afresh for each query.
const maxPlansPerType = 32

var scanPlans sync.Map // reflect.Type -> *planSet

// planFor returns the plan for info's type reading columns.
func planFor(info *ModelInfo, columns []string) *scanPlan {
	loaded, ok := scanPlans.Load(info.Type)
	if !ok {
		loaded, _ = scanPlans.LoadOrStore(info.Type, &planSet{})
	}
	set := loaded.(*planSet)
	if plans := set.plans.Load(); plans != nil {
		for _, plan := range *plans {
			if sameColumns(plan.columns, columns) {
				return plan
			}
		}
	}

	plan := buildPlan(info, columns)
	set.mu.Lock()
	defer set.mu.Unlock()
	var current []*scanPlan
	if plans := set.plans.Load(); plans != nil {
		current = *plans
		for _, existing := range current {
			if sameColumns(existing.columns, columns) {
				return existing
			}
		}
	}
	if len(current) < maxPlansPerType {
		next := append(append(make([]*scanPlan, 0, len(current)+1), current...), plan)
		set.plans.Store(&next)
	}
	return plan
}

func sameColumns(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func buildPlan(info *ModelInfo, columns []string) *scanPlan {
	plan := &scanPlan{
		columns:          append([]string(nil), columns...),
		slots:            make([]planSlot, len(columns)),
		firstUnknown:     -1,
		firstUnreachable: -1,
	}
	// A throwaway value to walk each field's path on, so a field that
	// cannot be set is found once here rather than on every row.
	probe := reflect.New(info.Type).Elem()
	for i, column := range columns {
		field, ok := info.ByColumn[column]
		if !ok {
			if plan.firstUnknown < 0 {
				plan.firstUnknown = i
			}
			continue
		}
		fieldValue, err := fieldByIndex(probe, field.Index)
		if err != nil {
			if plan.firstUnreachable < 0 {
				plan.firstUnreachable, plan.unreachable = i, err
			}
			continue
		}
		slot := classifySlot(fieldValue.Type())
		slot.index = field.Index
		slot.viaPointer = crossesPointer(info.Type, field.Index)
		plan.slots[i] = slot
	}
	return plan
}

// classifySlot decides how a field of typ is scanned. The order is
// scanDestination's: time first, then pointers and scanners.
func classifySlot(typ reflect.Type) planSlot {
	switch {
	case isTimeLike(typ):
		return planSlot{kind: slotTime, typ: typ}
	case typ.Kind() == reflect.Pointer || reflect.PointerTo(typ).Implements(scannerType):
		return planSlot{kind: slotAddr, typ: typ}
	}
	if newPlain, ok := plainFields[typ]; ok {
		return planSlot{kind: slotPlain, typ: typ, newPlain: newPlain}
	}
	return planSlot{kind: slotHolder, typ: typ}
}

// crossesPointer reports whether the path to a field passes through a
// pointer, which only an embedded pointer struct does.
func crossesPointer(typ reflect.Type, index []int) bool {
	for _, position := range index {
		if typ.Kind() == reflect.Pointer {
			return true
		}
		typ = typ.Field(position).Type
	}
	return false
}

// mappingError is what the first row of a result set reports for this
// plan: an unmapped column under strict mapping, or a field that cannot be
// set, whichever comes first.
func (p *scanPlan) mappingError(info *ModelInfo, strict bool) error {
	at, cause := p.firstUnreachable, p.unreachable
	if strict && p.firstUnknown >= 0 && (at < 0 || p.firstUnknown < at) {
		at, cause = p.firstUnknown, nil
	}
	if at < 0 {
		return nil
	}
	return newMappingError(info.Type.String(), p.columns[at], cause)
}

// rowScanner holds one result set's destinations. It is built once per
// result set and re-pointed at each row.
type rowScanner struct {
	plan     *scanPlan
	dest     []any
	plain    []plainScanner
	times    []*timeScanner
	holders  []*holderScanner
	finishes []*holderScanner
}

func (p *scanPlan) scanner() *rowScanner {
	s := &rowScanner{plan: p, dest: make([]any, len(p.slots))}
	for i := range p.slots {
		switch slot := &p.slots[i]; slot.kind {
		case slotDiscard:
			s.dest[i] = discard{}
		case slotPlain:
			if s.plain == nil {
				s.plain = make([]plainScanner, len(p.slots))
			}
			s.plain[i] = slot.newPlain()
			s.dest[i] = s.plain[i]
		case slotTime:
			if s.times == nil {
				s.times = make([]*timeScanner, len(p.slots))
			}
			s.times[i] = &timeScanner{}
			s.dest[i] = s.times[i]
		case slotHolder:
			if s.holders == nil {
				s.holders = make([]*holderScanner, len(p.slots))
			}
			s.holders[i] = newHolderScanner(slot.typ)
			s.dest[i] = s.holders[i].holder
			s.finishes = append(s.finishes, s.holders[i])
		}
	}
	return s
}

// point aims every destination at row's fields. row must be addressable.
func (s *rowScanner) point(row reflect.Value, info *ModelInfo) error {
	for i := range s.plan.slots {
		slot := &s.plan.slots[i]
		if slot.kind == slotDiscard {
			continue
		}
		var field reflect.Value
		if slot.viaPointer {
			var err error
			if field, err = fieldByIndex(row, slot.index); err != nil {
				return newMappingError(info.Type.String(), s.plan.columns[i], err)
			}
		} else {
			field = row
			for _, position := range slot.index {
				field = field.Field(position)
			}
		}
		switch slot.kind {
		case slotAddr:
			s.dest[i] = field.Addr().Interface()
		case slotPlain:
			s.plain[i].point(field)
		case slotTime:
			s.times[i].target = field
		case slotHolder:
			s.holders[i].field = field
		}
	}
	return nil
}

// finish moves what the holders received into their fields.
func (s *rowScanner) finish() {
	for _, holder := range s.finishes {
		holder.finish()
	}
}

// plainScanner scans one column into a field of a built-in type.
type plainScanner interface {
	sql.Scanner
	point(field reflect.Value)
}

// plainField is the plainScanner for a field of type T.
type plainField[T any] struct {
	p *T
	// value is the conversion's scratch space, kept here because a local
	// would escape through its Scan method: an allocation per field per row.
	value sql.Null[T]
}

func (s *plainField[T]) point(field reflect.Value) { s.p = field.Addr().Interface().(*T) }

// Scan leaves the field zero for a NULL, and otherwise converts as
// database/sql converts into *T.
func (s *plainField[T]) Scan(src any) error {
	var zero T
	if src == nil {
		*s.p = zero
		return nil
	}
	// An int64 into an int is the commonest conversion there is, and
	// database/sql makes it by formatting the number and parsing it back.
	// Where int is 64 bits that is exactly int(v).
	if p, ok := any(s.p).(*int); ok && strconv.IntSize == 64 {
		if v, ok := src.(int64); ok {
			*p = int(v)
			return nil
		}
	}
	if err := s.value.Scan(src); err != nil {
		return err
	}
	*s.p = s.value.V
	s.value.V = zero // so a []byte is not kept alive past its row
	return nil
}

func plain[T any]() (reflect.Type, func() plainScanner) {
	return reflect.TypeFor[T](), func() plainScanner { return &plainField[T]{} }
}

// plainFields are the types with a plainField: exactly these types, not
// types defined on them, which database/sql converts by reflection with
// different rules (a defined string type refuses an int64, say).
var plainFields = func() map[reflect.Type]func() plainScanner {
	fields := map[reflect.Type]func() plainScanner{}
	for _, entry := range []func() (reflect.Type, func() plainScanner){
		plain[string], plain[[]byte], plain[bool],
		plain[int], plain[int8], plain[int16], plain[int32], plain[int64],
		plain[uint], plain[uint8], plain[uint16], plain[uint32], plain[uint64],
		plain[float32], plain[float64],
	} {
		typ, newPlain := entry()
		fields[typ] = newPlain
	}
	return fields
}()

// holderScanner carries a NULL into a field of a type without a plainField,
// through a **T the result set reuses.
type holderScanner struct {
	holder any           // **T, handed to Scan
	loaded reflect.Value // *T, what Scan stored
	field  reflect.Value
}

func newHolderScanner(typ reflect.Type) *holderScanner {
	holder := reflect.New(reflect.PointerTo(typ))
	return &holderScanner{holder: holder.Interface(), loaded: holder.Elem()}
}

func (h *holderScanner) finish() {
	if h.loaded.IsNil() {
		h.field.SetZero()
		return
	}
	h.field.Set(h.loaded.Elem())
}

// scalarDestination is the destination for a single-column result read into
// target, which a result set reuses for every row, and what to call after
// each Scan.
func scalarDestination(target reflect.Value) (any, func()) {
	switch slot := classifySlot(target.Type()); slot.kind {
	case slotTime:
		return &timeScanner{target: target}, nil
	case slotAddr:
		return target.Addr().Interface(), nil
	case slotPlain:
		scanner := slot.newPlain()
		scanner.point(target)
		return scanner, nil
	default:
		holder := newHolderScanner(target.Type())
		holder.field = target
		return holder.holder, holder.finish
	}
}
