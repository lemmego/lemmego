package observe

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"
)

// The default recorder exists because sql.Register runs at package
// initialisation, long before an application has built anything. A wrapped
// driver therefore cannot be handed a recorder; it has to find one.
//
// This is slog's arrangement and it is the right one here for the same
// reason: the thing doing the recording is deep in a call stack that has no
// business knowing about the application's wiring.
var defaultRecorder atomic.Pointer[Recorder]

// SetDefault installs the recorder that [Wrap] and [RecordQuery] use.
//
// Called by observe/provider during boot. Statements executed before this
// are not recorded, which is ordinary: the connection pool opens before the
// recorder exists.
func SetDefault(r *Recorder) { defaultRecorder.Store(r) }

// Default returns the installed recorder, or nil when there is none.
//
// A nil *Recorder is usable and records nothing, so a caller does not have to
// check.
func Default() *Recorder { return defaultRecorder.Load() }

// SwapDefault installs r only if the installed default is old, reporting
// whether it did. observe/provider uses it so an application sharing its
// process (two tests in parallel) neither replaces another's recorder nor
// removes one that is not its own.
func SwapDefault(old, r *Recorder) bool { return defaultRecorder.CompareAndSwap(old, r) }

var contextRecorder atomic.Pointer[func(context.Context) (*Recorder, bool)]

// SetContextResolver installs how this package finds the recorder of the
// application a context belongs to: fn returns it (nil when that application
// records nothing) and whether ctx belongs to an application at all. This
// package cannot import the application (see
// deps_test.go), so observe/provider installs it from its init; there is one
// for the whole process and it is the same function whichever application
// installed it.
func SetContextResolver(fn func(context.Context) (*Recorder, bool)) {
	if fn == nil {
		contextRecorder.Store(nil)
		return
	}
	contextRecorder.Store(&fn)
}

// RecorderFor returns the recorder for work under ctx: the recorder of the
// application ctx belongs to, and the default only for work that belongs to
// no application. Every watcher that has a
// context records through it, which is what keeps two applications in one
// process — two tests in parallel — out of each other's store.
//
// Nil when there is none, and a nil *Recorder records nothing.
func RecorderFor(ctx context.Context) *Recorder {
	if ctx != nil {
		if fn := contextRecorder.Load(); fn != nil {
			if r, ok := (*fn)(ctx); ok {
				return r
			}
		}
	}
	return Default()
}

// RecordQuery records one statement against a store this package knows
// nothing about.
//
// This is the whole answer to "what about an application that does not use
// our database stack". [Wrap] covers everything reachable through
// database/sql, which is most things; this covers the rest — MongoDB, native
// pgx, a bespoke store — in one line, and the entry it produces is treated
// identically by the dashboard and by the MCP tools. There is no second-class
// tier.
//
//	started := time.Now()
//	cur, err := coll.Find(ctx, filter)
//	observe.RecordQuery(ctx, "mongo", "users.find", args, time.Since(started), err)
//
// Pass the watcher name you want the entry attributed to, so a reader can
// tell where it came from. Arguments are redacted before they are stored.
func RecordQuery(ctx context.Context, watcher, statement string, args []any, took time.Duration, err error) {
	rec := RecorderFor(ctx)
	// Asked before anything is rendered or marshalled. Redacting every bound
	// parameter for a statement that is about to be sampled away was the
	// expensive half of this path.
	//
	// Only for a statement that worked: a failed one is kept whatever the
	// rate, so asking would lose it.
	if err == nil && !rec.ShouldRecord(ctx) {
		return
	}
	if watcher == "" {
		watcher = "custom"
	}

	statement = normalisedFor(rec, statement)

	var rendered []string
	if rec.RecordsArgs() {
		rendered = make([]string, 0, len(args))
		for i, arg := range args {
			rendered = append(rendered, RedactValue(positionalName(i), arg))
		}
	}

	entry := Entry{
		Kind:     KindQuery,
		At:       time.Now().Add(-took),
		Duration: took,
		Level:    slog.LevelInfo,
		Summary:  collapseWhitespace(statement),
		Watcher:  watcher,
	}
	entry.Data = mustJSON(sqlPayload{
		SQL:         statement,
		Args:        rendered,
		Rows:        -1,
		Correlation: correlationOf(ctx),
	})
	if err != nil {
		entry.Level = slog.LevelError
		entry.Err = err.Error()
	}

	rec.Record(ctx, entry)
	rec.Watching(watcher)
}

func positionalName(i int) string { return "$" + itoa(i+1) }

// normalisedFor applies the recorder's statement policy.
//
// A free function rather than a method so both query paths — the driver
// wrapper and this one — read the same way and cannot drift into recording
// the shape in one and the text in the other.
func normalisedFor(rec *Recorder, statement string) string {
	if rec.NormalisesStatements() {
		return NormaliseSQL(statement)
	}
	return statement
}
