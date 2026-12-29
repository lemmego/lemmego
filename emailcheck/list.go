package emailcheck

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"strings"
	"sync"
	"sync/atomic"
)

//go:generate go run ./internal/gendisposable

// disposableList is the embedded list, gzipped: a header of # lines, then one
// normalised domain per line. It is read-only data in the binary, so holding
// it costs nothing until builtinDomains first unpacks it.
//
// It is compressed for size (about a third of the text) and so that a
// refresh adds one opaque file to a commit rather than thousands of lines of
// third-party domain names; the generator prints what changed instead.
//
//go:embed disposable_domains.txt.gz
var disposableList []byte

// builtinLoads counts how many times the list has been built, which a test
// reads to prove that importing the package and building a Checker do not.
var builtinLoads atomic.Int32

var builtinOnce = sync.OnceValue(buildBuiltin)

// builtinDomains returns the built-in list as a set, building it on the first
// call. Its keys are slices of one unpacked string, so the set copies no
// strings of its own.
func builtinDomains() map[string]struct{} { return builtinOnce() }

func buildBuiltin() map[string]struct{} {
	builtinLoads.Add(1)
	text := unpackList(disposableList)
	set := make(map[string]struct{}, strings.Count(text, "\n"))
	for rest := text; rest != ""; {
		line, tail, _ := strings.Cut(rest, "\n")
		rest = tail
		if line == "" || line[0] == '#' {
			continue
		}
		set[line] = struct{}{}
	}
	return set
}

// unpackList gunzips the embedded list. The file is generated and embedded,
// so a failure is a broken build, and it panics rather than letting every
// address pass as permanent with nothing to say so.
func unpackList(packed []byte) string {
	r, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		panic("emailcheck: the embedded disposable list is not gzip: " + err.Error())
	}
	var text strings.Builder
	text.Grow(len(packed) * 3)
	if _, err := io.Copy(&text, r); err != nil {
		panic("emailcheck: the embedded disposable list is corrupt: " + err.Error())
	}
	return text.String()
}
