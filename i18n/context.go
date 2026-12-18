package i18n

import (
	"context"
	"sync/atomic"
)

type contextKey struct{}

// fallback is the translator returned when a context carries none.
//
// It exists so that a worker, a CLI command, a test or a code path nobody
// thought about gets readable English rather than raw keys. A nil translator
// returned from FromContext would push a nil check into every caller, and the
// one caller that forgot it would panic inside a mail render at three in the
// morning.
var fallback atomic.Pointer[Translator]

// SetDefault installs the translator that [FromContext] returns when a
// context carries none and belongs to no application. The provider calls it
// once at boot.
func SetDefault(t *Translator) { fallback.Store(t) }

// SwapDefault installs t only if the process default is old, reporting
// whether it did. The provider uses it so an application sharing its process
// (two tests in parallel) neither replaces another's default nor removes one
// that is not its own.
func SwapDefault(old, t *Translator) bool { return fallback.CompareAndSwap(old, t) }

var appTranslator atomic.Pointer[func(context.Context) (*Translator, bool)]

// SetContextResolver installs how [FromContext] finds the default translator
// of the application a context belongs to: fn returns it (nil when that
// application translates nothing) and whether ctx belongs to an application
// at all. This package cannot import the application, so i18n/provider
// installs it from its init; there is one for the whole process and it is
// the same function whichever application installed it.
func SetContextResolver(fn func(context.Context) (*Translator, bool)) {
	if fn == nil {
		appTranslator.Store(nil)
		return
	}
	appTranslator.Store(&fn)
}

// Default returns the process-wide translator.
//
// Never nil: with nothing installed it is an empty catalogue in English,
// which returns every key unchanged. That is the right degradation, because
// the alternative is a panic in whichever path was not wired up.
func Default() *Translator {
	if t := fallback.Load(); t != nil {
		return t
	}
	return emptyTranslator()
}

// With returns a context carrying a translator.
//
// This is the primitive the rest of the framework is built on, and the reason
// it takes a context.Context rather than an app.Context: mail, notify, queue
// and tasker only ever have the former, and a per-recipient locale has to
// reach a mail body rendered on a worker goroutine with no request anywhere
// near it.
func With(ctx context.Context, t *Translator) context.Context {
	if t == nil {
		return ctx
	}
	return context.WithValue(ctx, contextKey{}, t)
}

// FromContext returns the translator a context carries; else the default
// translator of the application the context belongs to, so two applications
// in one process (two tests in parallel) each translate with their own
// catalogue; else the process default. It never returns nil.
func FromContext(ctx context.Context) *Translator {
	if ctx != nil {
		if t, ok := ctx.Value(contextKey{}).(*Translator); ok && t != nil {
			return t
		}
		if fn := appTranslator.Load(); fn != nil {
			if t, ok := (*fn)(ctx); ok {
				if t != nil {
					return t
				}
				return emptyTranslator()
			}
		}
	}
	return Default()
}

// LocaleOf returns the locale a context carries, or "" if it carries none.
//
// Empty rather than the default locale, because its callers need to tell
// "this request chose a language" from "nobody said": mail's renderer uses it
// to decide whether to look for a locale subdirectory of templates, and
// looking for one named after the default is a wasted stat on every send.
//
// Its shape — func(context.Context) string — is what lets mail accept it
// without importing this package.
func LocaleOf(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	t, ok := ctx.Value(contextKey{}).(*Translator)
	if !ok || t == nil {
		return ""
	}
	return t.Locale()
}

// emptyTranslator is an English catalogue with no messages in it, so every
// key renders as itself.
func emptyTranslator() *Translator {
	cat, err := NewCatalog("en")
	if err != nil {
		// "en" is a valid tag, so this cannot happen; panicking is still
		// better than returning nil into the no-nil-ever contract above.
		panic("i18n: " + err.Error())
	}
	return cat.In("en")
}
