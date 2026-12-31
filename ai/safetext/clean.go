package safetext

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Clean removes what can make text say something other than what it shows:
// control characters other than tab and newline, the bidirectional
// embedding, override and isolate controls (U+202A–U+202E, U+2066–U+2069),
// the directional marks (U+200E, U+200F, U+061C), the byte-order mark, and
// the Unicode tag characters (U+E0000–U+E007F) that smuggle invisible
// instructions. A carriage return, CRLF, and the line and paragraph
// separators (U+2028, U+2029) become a newline, and invalid UTF-8 becomes
// U+FFFD.
//
// The zero-width joiner stays, because emoji sequences need it.
func Clean(s string) string {
	if cleanAlready(s, true) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == '\r':
			if i < len(s) && s[i] == '\n' {
				continue
			}
			b.WriteByte('\n')
		case r == '\u2028' || r == '\u2029':
			b.WriteByte('\n')
		case r == utf8.RuneError && size == 1:
			b.WriteRune(unicode.ReplacementChar)
		case dropped(r, true):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// CleanLine is Clean for a value shown on one line — a title, a label, an
// option: every newline and tab becomes a space, runs of spaces become one,
// and the ends are trimmed.
func CleanLine(s string) string {
	s = Clean(s)
	if strings.IndexAny(s, "\n\t") < 0 && !strings.Contains(s, "  ") && strings.TrimSpace(s) == s {
		return s
	}
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		return r
	}, s)), " ")
}

// IsClean reports whether s has nothing Clean would remove or replace.
func IsClean(s string) bool { return cleanAlready(s, true) }

func cleanAlready(s string, multiline bool) bool {
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			return false
		}
		if r == '\r' || r == '\u2028' || r == '\u2029' || dropped(r, multiline) {
			return false
		}
		i += size
	}
	return true
}

// dropped reports whether Clean removes r.
func dropped(r rune, multiline bool) bool {
	switch {
	case r == '\n' || r == '\t':
		return !multiline
	case r < 0x20 || (r >= 0x7f && r <= 0x9f):
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true
	case r == 0x200e || r == 0x200f || r == 0x061c || r == 0xfeff:
		return true
	case r >= 0xe0000 && r <= 0xe007f:
		return true
	}
	return false
}

// Truncate cuts s to at most n runes, never inside a rune.
func Truncate(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}

// Len is the length of s in runes, which is what every cap in this package
// and in ai/parts counts.
func Len(s string) int { return utf8.RuneCountInString(s) }
