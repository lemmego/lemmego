package config

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// RedisSettings is the application's one shared Redis connection, which the
// cache, the queue and the session fall back to when their own settings name
// none.
type RedisSettings struct {
	URL      string // REDIS_URL as given, when set
	Host     string // REDIS_HOST, default "localhost"
	Port     int    // REDIS_PORT, default 6379
	Password string `secret:"true"` // REDIS_PASSWORD
	DB       int    // REDIS_DB, default 0
}

// Addr is Host:Port.
func (r RedisSettings) Addr() string {
	return net.JoinHostPort(r.Host, strconv.Itoa(r.Port))
}

// SharedRedis reads the shared connection: REDIS_URL first, when set, and
// then REDIS_HOST, REDIS_PORT, REDIS_PASSWORD and REDIS_DB, each of which
// replaces the matching part of the URL when it is set.
//
// Every module that reads it does so through its own scoped Env, so a bad
// REDIS_PORT is reported once, labelled with every module that read it.
func SharedRedis(env *Env) RedisSettings {
	r := RedisSettings{Host: "localhost", Port: 6379}
	if raw, ok := env.Lookup("REDIS_URL"); ok {
		r.URL = raw
		if !parseRedisURL(raw, &r) {
			env.Problem("REDIS_URL", `not a Redis URL; use redis://[:password@]host[:port][/db]`)
		}
	}
	r.Host = env.String("REDIS_HOST", r.Host)
	r.Port = env.Int("REDIS_PORT", r.Port)
	r.Password = env.String("REDIS_PASSWORD", r.Password)
	r.DB = env.Int("REDIS_DB", r.DB)
	return r
}

func parseRedisURL(raw string, r *RedisSettings) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "redis" && u.Scheme != "rediss") || u.Hostname() == "" {
		return false
	}
	r.Host = u.Hostname()
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil {
			return false
		}
		r.Port = n
	}
	if u.User != nil {
		if password, ok := u.User.Password(); ok {
			r.Password = password
		}
	}
	if db := strings.Trim(u.Path, "/"); db != "" {
		n, err := strconv.Atoi(db)
		if err != nil {
			return false
		}
		r.DB = n
	}
	return true
}
