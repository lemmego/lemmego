package observe

import "unicode/utf8"

// Clip shortens s to at most max bytes, ending in an ellipsis when it cut.
//
// Cut on a rune boundary, so a clipped value is still valid UTF-8: a column
// with a utf8mb4 charset refuses a string that ends halfway through a
// character, which would fail the very write the clipping was for.
func Clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	const ellipsis = "…"
	cut := max - len(ellipsis)
	if cut <= 0 {
		return ""
	}
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + ellipsis
}
