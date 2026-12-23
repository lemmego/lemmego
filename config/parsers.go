package config

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The parsers below are for Env.Value, for variables whose format the plain
// readers do not cover. Each error is written as the reason a person reads in
// the report.

// Seconds reads a whole number of seconds ("300"), or a Go duration with a
// unit ("5m"), for a variable documented in seconds such as CACHE_TTL.
func Seconds(s string) (time.Duration, error) {
	return unitDuration(s, time.Second, `not a number of seconds; use a whole number, for example "300"`)
}

// Hours reads a whole number of hours ("24"), or a Go duration with a unit.
func Hours(s string) (time.Duration, error) {
	return unitDuration(s, time.Hour, `not a number of hours; use a whole number, for example "24"`)
}

// DurationOrMinutes reads a Go duration ("2h", "90m"), or a bare whole number
// as minutes — SESSION_LIFETIME=120, as existing .env files spell it.
func DurationOrMinutes(s string) (time.Duration, error) {
	return unitDuration(s, time.Minute, `not a duration; use minutes or a unit, for example "120" or "2h"`)
}

func unitDuration(s string, unit time.Duration, reason string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if n < 0 {
			return 0, reasonError("must not be negative")
		}
		return time.Duration(n) * unit, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, reasonError(reason)
	}
	return d, nil
}

// ParseSameSite reads a cookie SameSite mode: lax, strict, none or default
// (also the numbers net/http assigns them).
func ParseSameSite(s string) (http.SameSite, error) {
	mode, err := parseSameSite(s)
	if err != nil {
		return mode, reasonError("not a SameSite mode; use lax, strict or none")
	}
	return mode, nil
}

// ParseQuery reads a query string of parameters, as DB_PARAMS holds:
// "sslmode=disable&connect_timeout=5". A repeated name keeps its first value.
func ParseQuery(s string) (map[string]string, error) {
	values, err := url.ParseQuery(strings.TrimSpace(s))
	if err != nil {
		return nil, reasonError(`not a query string; use name=value pairs joined by "&", for example "sslmode=disable"`)
	}
	out := make(map[string]string, len(values))
	for name, list := range values {
		if name == "" {
			continue
		}
		if len(list) > 0 {
			out[name] = list[0]
		} else {
			out[name] = ""
		}
	}
	return out, nil
}
