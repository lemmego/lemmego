package mcp

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"lemmego.org/app"
)

// configTree is every configuration the application resolved — app.Config,
// the application's settings, each module's — as one JSON-shaped tree with
// its secrets withheld, keyed by type: "app.Config", "cache.Config",
// "observe/provider.Config", "configs.Settings".
func configTree(a app.App) map[string]any {
	tree := map[string]any{}
	for _, cfg := range app.Configs(a) {
		tree[configName(reflect.TypeOf(cfg))] = dumpValue(reflect.ValueOf(cfg), 0)
	}
	return tree
}

// configName names a configuration by its package and type: the path under
// lemmego.org for a module, so the three provider.Config types are told
// apart, and the package name alone for the application's own.
func configName(t reflect.Type) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	pkg := t.PkgPath()
	if rest, ok := strings.CutPrefix(pkg, "lemmego.org/"); ok {
		pkg = rest
	} else if i := strings.LastIndex(pkg, "/"); i >= 0 {
		pkg = pkg[i+1:]
	}
	if pkg == "" {
		return t.Name()
	}
	return pkg + "." + t.Name()
}

// configByPackage returns the resolved configuration whose type lives in
// pkgPath, such as lemmego.org/cache — read without importing that module,
// so this tool does not link every module it can describe.
func configByPackage(a app.App, pkgPath string) (reflect.Value, bool) {
	for _, cfg := range app.Configs(a) {
		v := reflect.ValueOf(cfg)
		for v.Kind() == reflect.Pointer && !v.IsNil() {
			v = v.Elem()
		}
		if v.Kind() == reflect.Struct && v.Type().PkgPath() == pkgPath && v.Type().Name() == "Config" {
			return v, true
		}
	}
	return reflect.Value{}, false
}

// driverOf reads the Driver field of the module configuration in pkgPath.
func driverOf(a app.App, pkgPath string) string {
	v, ok := configByPackage(a, pkgPath)
	if !ok {
		return ""
	}
	if field := v.FieldByName("Driver"); field.IsValid() && field.Kind() == reflect.String {
		return field.String()
	}
	return ""
}

const maxDumpDepth = 12

var durationType = reflect.TypeFor[time.Duration]()

// dumpValue turns a configuration value into plain maps, slices and scalars,
// withholding secrets on the way down.
//
// A secret is recognised three ways, because each misses something the
// others catch: by its field's name (Password, Secret, Key, Token — the
// fragments IsSecretKey matches), by a `secret:"true"` tag on a field whose
// name says nothing, and by its key in a string-keyed map — a disk's
// Settings["secret"], which no struct tag can mark. A URL carrying a password
// keeps its host and loses the password.
func dumpValue(v reflect.Value, depth int) any {
	if !v.IsValid() {
		return nil
	}
	if depth > maxDumpDepth {
		return "…"
	}
	if v.Type() == durationType {
		return time.Duration(v.Int()).String()
	}
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return nil
		}
		return dumpValue(v.Elem(), depth+1)
	case reflect.Interface:
		if v.IsNil() {
			return nil
		}
		inner := v.Elem()
		switch inner.Kind() {
		case reflect.Pointer, reflect.Struct, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
			// A handle — a pool, a client — rather than configuration. Its
			// type says what was given without walking into its internals.
			return fmt.Sprintf("<%s>", inner.Type())
		}
		return dumpValue(inner, depth+1)
	case reflect.Struct:
		out := map[string]any{}
		t := v.Type()
		for i := range t.NumField() {
			field := t.Field(i)
			if !field.IsExported() || skipKind(field.Type.Kind()) {
				continue
			}
			value := v.Field(i)
			if field.Tag.Get("secret") == "true" || IsSecretKey(field.Name) {
				if redacted, ok := redactSecret(value); ok {
					out[field.Name] = redacted
					continue
				}
			}
			out[field.Name] = dumpValue(value, depth+1)
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return nil
		}
		if v.Type().Key().Kind() != reflect.String {
			return fmt.Sprintf("<%s>", v.Type())
		}
		out := make(map[string]any, v.Len())
		iter := v.MapRange()
		for iter.Next() {
			key := iter.Key().String()
			if IsSecretKey(key) {
				if redacted, ok := redactSecret(iter.Value()); ok {
					out[key] = redacted
					continue
				}
			}
			out[key] = dumpValue(iter.Value(), depth+1)
		}
		return out
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			return nil
		}
		if v.Type().Elem().Kind() == reflect.Uint8 {
			// Raw JSON, such as a Typesense collection schema.
			return RedactValue("", string(v.Bytes()))
		}
		out := make([]any, 0, v.Len())
		for i := range v.Len() {
			out = append(out, dumpValue(v.Index(i), depth+1))
		}
		return out
	case reflect.String:
		return RedactValue("", v.String())
	case reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return nil
	default:
		return v.Interface()
	}
}

func skipKind(k reflect.Kind) bool {
	return k == reflect.Func || k == reflect.Chan || k == reflect.UnsafePointer
}

// redactSecret withholds a secret's value: a string, bytes, or a map or
// slice of them, whole. An empty one stays empty — "not set" is worth
// knowing and gives nothing away — and a number or a struct under a
// secret-looking name is not withheld, because over-matching the name
// (KeyLength, KeysPath's struct) is the price of matching it at all.
func redactSecret(v reflect.Value) (any, bool) {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil, true
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.String:
		if v.Len() == 0 {
			return "", true
		}
		return Redacted, true
	case reflect.Slice, reflect.Array, reflect.Map:
		if v.Len() == 0 {
			return dumpValue(v, 0), true
		}
		return Redacted, true
	}
	return nil, false
}

// lookupConfig finds a dot-separated key in the tree: a configuration's name
// ("cache.Config"), then field names, matched without regard to case
// ("session.config.cookie.name").
func lookupConfig(tree map[string]any, key string) (any, bool) {
	names := make([]string, 0, len(tree))
	for name := range tree {
		names = append(names, name)
	}
	// Longest first, so "observe/provider.Config" is not shadowed by a
	// shorter name it happens to start with.
	sort.Slice(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })

	lower := strings.ToLower(key)
	for _, name := range names {
		prefix := strings.ToLower(name)
		if lower != prefix && !strings.HasPrefix(lower, prefix+".") {
			continue
		}
		value := tree[name]
		rest := strings.TrimPrefix(key[len(name):], ".")
		for _, segment := range strings.Split(rest, ".") {
			if segment == "" {
				continue
			}
			node, ok := value.(map[string]any)
			if !ok {
				return nil, false
			}
			found := false
			for field, inner := range node {
				if strings.EqualFold(field, segment) {
					value, found = inner, true
					break
				}
			}
			if !found {
				return nil, false
			}
		}
		return value, true
	}
	return nil, false
}
