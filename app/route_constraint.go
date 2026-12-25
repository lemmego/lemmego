package app

// Constraint decides whether a path placeholder's value is acceptable. Give
// one to Route.Where: a request whose value it refuses answers 404, and a URL
// built with such a value is an error.
//
// It runs on every request to the route, so keep it to a scan of the string:
// the ones here allocate nothing.
type Constraint func(value string) bool

// Digits accepts one or more ASCII digits, such as an auto-increment id.
func Digits(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

// Alpha accepts one or more ASCII letters.
func Alpha(value string) bool {
	return value != "" && every(value, isLetter)
}

// AlphaNumeric accepts one or more ASCII letters and digits.
func AlphaNumeric(value string) bool {
	return value != "" && every(value, func(c byte) bool { return isLetter(c) || isDigit(c) })
}

// Slug accepts lower-case ASCII letters and digits in runs joined by single
// hyphens, such as "hello-world-2".
func Slug(value string) bool {
	if value == "" || value[0] == '-' || value[len(value)-1] == '-' {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case ('a' <= c && c <= 'z') || isDigit(c):
		case c == '-' && value[i-1] != '-':
		default:
			return false
		}
	}
	return true
}

// UUID accepts a UUID in its canonical 8-4-4-4-12 hexadecimal form, either
// case.
func UUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := value[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !isDigit(c) && !('a' <= c && c <= 'f') && !('A' <= c && c <= 'F') {
			return false
		}
	}
	return true
}

// OneOf accepts exactly one of values.
func OneOf(values ...string) Constraint {
	return func(value string) bool {
		for _, v := range values {
			if v == value {
				return true
			}
		}
		return false
	}
}

func every(s string, ok func(byte) bool) bool {
	for i := 0; i < len(s); i++ {
		if !ok(s[i]) {
			return false
		}
	}
	return true
}

func isLetter(c byte) bool { return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') }
func isDigit(c byte) bool  { return '0' <= c && c <= '9' }
