package provider

import (
	"strings"

	"lemmego.org/config"
	"lemmego.org/i18n"
)

// Config is which locales an application speaks and how a request's locale
// is chosen. The provider resolves it in the configure phase from I18N_* and
// publishes it as *provider.Config, which authz reads too.
type Config struct {
	// Supported lists the locales, the first being the default and the
	// fallback: I18N_LOCALES, comma separated, default English only.
	Supported []string

	// Path is the catalogue directory: I18N_PATH, default DefaultPath. It is
	// where `publish` writes the framework's and modules' English too.
	Path string

	// CookieName is where a chosen locale is remembered: I18N_COOKIE,
	// default DefaultCookie; "-" disables the cookie entirely.
	CookieName string

	// QueryKey enables ?lang=fr when set: I18N_QUERY_KEY. Off by default: it
	// is a switch anybody can flip on anybody else's link, which is fine for
	// development and for a language picker and wrong as an always-on
	// default.
	QueryKey string

	// CountryHeader is the request header holding a geolocating proxy's
	// country code, consulted when the provider has CountryLocales:
	// I18N_COUNTRY_HEADER, default DefaultCountryHeader, Cloudflare's. Trust
	// it only behind a proxy that sets it and strips a client's own.
	CountryHeader string
}

// DefaultConfig is English only, catalogues in resources/lang, the locale
// remembered in a cookie named locale, and no query parameter.
func DefaultConfig() Config {
	return Config{
		Supported:     []string{"en"},
		Path:          DefaultPath,
		CookieName:    DefaultCookie,
		CountryHeader: DefaultCountryHeader,
	}
}

// ConfigFromEnv reads I18N_LOCALES, I18N_PATH, I18N_COOKIE, I18N_QUERY_KEY
// and I18N_COUNTRY_HEADER, starting from DefaultConfig. An empty variable is
// unset, so a stray "I18N_PATH=" in a production .env keeps resources/lang
// rather than publishing to the filesystem root.
func ConfigFromEnv(env *config.Env) Config {
	cfg := DefaultConfig()
	cfg.Supported = env.List("I18N_LOCALES", cfg.Supported)
	cfg.Path = strings.TrimRight(env.String("I18N_PATH", cfg.Path), "/")
	cfg.CookieName = env.String("I18N_COOKIE", cfg.CookieName)
	cfg.QueryKey = env.String("I18N_QUERY_KEY", cfg.QueryKey)
	cfg.CountryHeader = env.String("I18N_COUNTRY_HEADER", cfg.CountryHeader)
	return cfg
}

// Validate reports a configuration no request could be served a language
// from.
func (c *Config) Validate() error {
	var problems config.Problems
	add := func(key, reason string) { problems = append(problems, config.Problem{Key: key, Reason: reason}) }
	if len(c.Supported) == 0 {
		add("I18N_LOCALES", "the application needs at least one locale; the first is the default")
	} else if _, err := i18n.NewNegotiator(c.Supported...); err != nil {
		problems = append(problems, config.Problem{Key: "I18N_LOCALES", Value: strings.Join(c.Supported, ","), Reason: err.Error()})
	}
	if c.Path == "" {
		add("I18N_PATH", "the catalogue needs a directory")
	}
	if c.CookieName == "" {
		add("I18N_COOKIE", `the locale cookie needs a name, or "-" for none`)
	}
	if c.CountryHeader == "" {
		add("I18N_COUNTRY_HEADER", "the country header needs a name")
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}
