package inertia

import (
	"reflect"
	"slices"
	"sync/atomic"
)

// The page names its merging, prepending, deep-merging, matched and deferred
// props in lists. The protocol implementation builds each by ranging over the
// props map, so they came out in map iteration order: two renders of one page
// differed in bytes, which defeats any comparison or cache of a response, and
// two pages built from the same props — a struct's and a map's — differed too.
// The client treats each list as a set, so sorting it changes nothing it does.
//
// The lists are sorted by key, not by a struct's field order, so a page reads
// the same whichever way its props were given.
//
// The page type is unexported, so it is found by its package and name and its
// lists by their field names, once. Should a later version rename one, that
// list is left as it is: the test of a page rendered fifty times says so.

const protocolPackage = "github.com/romsar/gonertia/v3"

// pageListNames are the page's fields that are sets of prop keys.
var (
	pageListNames      = []string{"MergeProps", "PrependProps", "DeepMergeProps", "MatchPropsOn"}
	pageGroupListNames = []string{"DeferredProps"}
)

type pageListsPlan struct {
	typ    reflect.Type
	lists  [][]int // []string fields
	groups [][]int // map[string][]string fields
}

var pageLists atomic.Pointer[pageListsPlan]

func planPageLists(t reflect.Type) *pageListsPlan {
	if plan := pageLists.Load(); plan != nil && plan.typ == t {
		return plan
	}
	if t.PkgPath() != protocolPackage || t.Name() != "page" {
		return nil
	}
	plan := &pageListsPlan{typ: t}
	stringsType := reflect.TypeFor[[]string]()
	groupsType := reflect.TypeFor[map[string][]string]()
	for _, name := range pageListNames {
		if f, ok := t.FieldByName(name); ok && f.Type == stringsType {
			plan.lists = append(plan.lists, f.Index)
		}
	}
	for _, name := range pageGroupListNames {
		if f, ok := t.FieldByName(name); ok && f.Type == groupsType {
			plan.groups = append(plan.groups, f.Index)
		}
	}
	pageLists.Store(plan)
	return plan
}

// sortPageLists sorts the prop lists of a page about to be marshalled, in
// place. Anything that is not the page is left alone.
func sortPageLists(v any) {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return
	}
	rv = rv.Elem()
	plan := planPageLists(rv.Type())
	if plan == nil {
		return
	}
	for _, index := range plan.lists {
		slices.Sort(rv.FieldByIndex(index).Interface().([]string))
	}
	for _, index := range plan.groups {
		for _, keys := range rv.FieldByIndex(index).Interface().(map[string][]string) {
			slices.Sort(keys)
		}
	}
}
