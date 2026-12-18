package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Problem is one setting that needs fixing: the variable, what it held, the
// module that read it, and why it is wrong.
//
// Value is never a secret. A Problem recorded through an Env has its value
// redacted when the key looks secret (a password, a key, a token, a DSN) or
// the value is a URL carrying a password, so a report can be printed, logged
// or pasted into an issue as it is.
type Problem struct {
	Key    string // the variable, such as DB_PORT; empty for a rule with no single variable
	Value  string // what it held, trimmed; empty when it was not set
	Scope  string // who read it, such as "db"; several are comma separated
	Reason string // why it is wrong, written to be read: "not a whole number"

	redacted bool
}

// Error reports the problem on one line.
func (p Problem) Error() string { return p.line() }

func (p Problem) line() string {
	var b strings.Builder
	b.WriteString(p.subject())
	if p.Reason != "" {
		if b.Len() > 0 {
			b.WriteString(" ")
		}
		b.WriteString(p.Reason)
	}
	if p.Scope != "" {
		b.WriteString(" [" + p.Scope + "]")
	}
	return b.String()
}

// subject is the first column: KEY="value", KEY=(redacted), or KEY alone when
// it was not set.
func (p Problem) subject() string {
	switch {
	case p.Key == "":
		return ""
	case p.redacted:
		return p.Key + "=(redacted)"
	case p.Value == "":
		return p.Key
	default:
		return fmt.Sprintf("%s=%q", p.Key, p.Value)
	}
}

// redact hides a secret-looking value.
func (p Problem) redact() Problem {
	if p.Value == "" || p.redacted {
		return p
	}
	if SecretKey(p.Key) {
		p.Value = ""
		p.redacted = true
		return p
	}
	p.Value = redactURL(p.Value)
	return p
}

// secretWords are the key segments that mark a variable as secret. A key is
// split on underscores, so MONKEY_COUNT is not secret and APP_KEY is.
var secretWords = map[string]bool{
	"PASSWORD": true, "PASS": true, "PASSWD": true, "PWD": true,
	"SECRET": true, "KEY": true, "APIKEY": true, "TOKEN": true,
	"DSN": true, "CREDENTIAL": true, "CREDENTIALS": true, "PRIVATE": true,
	"SALT": true, "AUTH": true,
}

// SecretKey reports whether a variable named key probably holds a secret:
// any underscore-separated part of it is PASSWORD, SECRET, KEY, TOKEN, DSN or
// a relative of those.
func SecretKey(key string) bool {
	for _, part := range strings.FieldsFunc(strings.ToUpper(key), func(r rune) bool {
		return r == '_' || r == '-' || r == '.'
	}) {
		if secretWords[part] {
			return true
		}
	}
	return false
}

// redactURL masks the password in a URL such as redis://:secret@host:6379.
func redactURL(value string) string {
	if !strings.Contains(value, "://") || !strings.Contains(value, "@") {
		return value
	}
	if u, err := url.Parse(value); err == nil {
		if u.User == nil {
			return value
		}
		if _, ok := u.User.Password(); !ok {
			return value
		}
		return u.Redacted()
	}
	// Unparsable — which is often why it is being reported — so mask by
	// hand: scheme://user:PASSWORD@rest.
	scheme, rest, _ := strings.Cut(value, "://")
	at := strings.LastIndex(rest, "@")
	if at < 0 {
		return value
	}
	user, _, hasPassword := strings.Cut(rest[:at], ":")
	if !hasPassword {
		return value
	}
	return scheme + "://" + user + ":xxxxx" + rest[at:]
}

// Problems is every setting that needs fixing, in the order they were read.
// It is the error an application's boot returns when its configuration
// cannot be used.
type Problems []Problem

// Error lists the problems as an aligned table, one per line, under a count.
func (ps Problems) Error() string {
	var b strings.Builder
	b.WriteString(ps.count())
	b.WriteString(":\n\n")
	b.WriteString(ps.table())
	return strings.TrimRight(b.String(), "\n")
}

// Report is the message an application prints when it cannot start: the
// table, and where the environment came from.
//
//	lemmego: the application cannot start — 2 settings need fixing:
//
//	  DB_PORT="54x2"        not a whole number       [db]
//	  STRIPE_SECRET_KEY     required and not set     [settings]
//
//	Loaded /srv/app/.env. Fix these in the environment or that file, then start again.
func (ps Problems) Report() string {
	return "lemmego: the application cannot start — " + ps.Error() + "\n\n" + loadedFooter() + "\n"
}

// Warning is Report for a command that carries on regardless, such as
// config:paths.
func (ps Problems) Warning() string {
	return "lemmego: warning — " + ps.Error() + "\n\n" + loadedFooter() + "\n"
}

func (ps Problems) count() string {
	if len(ps) == 1 {
		return "1 setting needs fixing"
	}
	return fmt.Sprintf("%d settings need fixing", len(ps))
}

func (ps Problems) table() string {
	subjectWidth, reasonWidth := 0, 0
	for _, p := range ps {
		subjectWidth = max(subjectWidth, len(p.subject()))
		reasonWidth = max(reasonWidth, len(p.Reason))
	}
	var b strings.Builder
	for _, p := range ps {
		line := "  "
		if subjectWidth > 0 {
			line += pad(p.subject(), subjectWidth) + "  "
		}
		line += pad(p.Reason, reasonWidth)
		if p.Scope != "" {
			line += "  [" + p.Scope + "]"
		}
		b.WriteString(strings.TrimRight(line, " "))
		b.WriteString("\n")
	}
	return b.String()
}

func pad(s string, width int) string {
	if len(s) >= width {
		return s
	}
	return s + strings.Repeat(" ", width-len(s))
}

func loadedFooter() string {
	if path := LoadedEnvFile(); path != "" {
		return "Loaded " + path + ". Fix these in the environment or that file, then start again."
	}
	return "No .env file was loaded. Fix these in the environment, then start again."
}

// AsProblems returns err's problems when it is, or wraps, Problems or a
// Problem, and otherwise a single Problem whose reason is err's message.
// Joined errors contribute each of theirs. scope labels any problem that has
// none.
func AsProblems(err error, scope string) Problems {
	if err == nil {
		return nil
	}
	var out Problems
	var collect func(error)
	collect = func(err error) {
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			for _, inner := range joined.Unwrap() {
				collect(inner)
			}
			return
		}
		var ps Problems
		var p Problem
		var pp *Problem
		switch {
		case errors.As(err, &ps):
			out = append(out, ps...)
		case errors.As(err, &pp) && pp != nil:
			out = append(out, *pp)
		case errors.As(err, &p):
			out = append(out, p)
		default:
			out = append(out, Problem{Reason: err.Error()})
		}
	}
	collect(err)
	for i := range out {
		if out[i].Scope == "" {
			out[i].Scope = scope
		}
	}
	return out
}
