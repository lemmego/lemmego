package provider

import (
	"strings"
	"time"

	"lemmego.org/config"
	"lemmego.org/emailcheck"
)

// Config is what the email checks accept and how they look domains up. The
// provider resolves it in the configure phase from EMAILCHECK_* and publishes
// it as *provider.Config.
type Config struct {
	// Allow lists domains that are never disposable, with their subdomains:
	// EMAILCHECK_ALLOW, comma separated. Allow wins over everything else.
	Allow []string

	// Block adds domains to the built-in disposable list, with their
	// subdomains: EMAILCHECK_BLOCK, comma separated.
	Block []string

	// MXHosts makes the disposable check look up the domain's mail servers
	// too, and treat a domain served by a disposable service as disposable:
	// EMAILCHECK_MX_HOSTS, default false.
	MXHosts bool

	// DNS turns the lookups on: EMAILCHECK_DNS, default true. Set it to
	// false in .env.test, or for offline development, and ReceivesMail
	// passes every address.
	DNS bool

	// Timeout bounds the lookups for one domain: EMAILCHECK_DNS_TIMEOUT,
	// default 2s.
	Timeout time.Duration

	// CacheTTL is how long a domain that receives mail is remembered:
	// EMAILCHECK_CACHE_TTL, default 1h. Zero turns the cache off.
	CacheTTL time.Duration

	// NegativeCacheTTL is how long a domain that does not receive mail is
	// remembered: EMAILCHECK_NEGATIVE_CACHE_TTL, default 10m. Zero turns it
	// off.
	NegativeCacheTTL time.Duration
}

// DefaultConfig is the built-in list alone, no mail-server check, lookups on
// with a two-second timeout, and the default cache lifetimes.
func DefaultConfig() Config {
	return Config{
		DNS:              true,
		Timeout:          emailcheck.DefaultTimeout,
		CacheTTL:         emailcheck.DefaultCacheTTL,
		NegativeCacheTTL: emailcheck.DefaultNegativeCacheTTL,
	}
}

// ConfigFromEnv reads EMAILCHECK_ALLOW, EMAILCHECK_BLOCK, EMAILCHECK_MX_HOSTS,
// EMAILCHECK_DNS, EMAILCHECK_DNS_TIMEOUT, EMAILCHECK_CACHE_TTL and
// EMAILCHECK_NEGATIVE_CACHE_TTL, starting from DefaultConfig. An empty
// variable is unset.
func ConfigFromEnv(env *config.Env) Config {
	cfg := DefaultConfig()
	cfg.Allow = env.List("EMAILCHECK_ALLOW", cfg.Allow)
	cfg.Block = env.List("EMAILCHECK_BLOCK", cfg.Block)
	cfg.MXHosts = env.Bool("EMAILCHECK_MX_HOSTS", cfg.MXHosts)
	cfg.DNS = env.Bool("EMAILCHECK_DNS", cfg.DNS)
	cfg.Timeout = env.Duration("EMAILCHECK_DNS_TIMEOUT", cfg.Timeout)
	cfg.CacheTTL = env.Duration("EMAILCHECK_CACHE_TTL", cfg.CacheTTL)
	cfg.NegativeCacheTTL = env.Duration("EMAILCHECK_NEGATIVE_CACHE_TTL", cfg.NegativeCacheTTL)
	return cfg
}

// Validate reports an entry that is not a domain, a timeout that would stop
// every lookup, and a negative cache lifetime.
func (c *Config) Validate() error {
	var problems config.Problems
	for _, list := range []struct {
		key     string
		domains []string
	}{{"EMAILCHECK_ALLOW", c.Allow}, {"EMAILCHECK_BLOCK", c.Block}} {
		key, domains := list.key, list.domains
		var bad []string
		for _, d := range domains {
			if _, ok := emailcheck.Domain(d); !ok {
				bad = append(bad, d)
			}
		}
		if len(bad) > 0 {
			problems = append(problems, config.Problem{Key: key, Value: strings.Join(bad, ","),
				Reason: "not a domain; list domains such as example.com, comma separated"})
		}
	}
	if c.Timeout <= 0 {
		problems = append(problems, config.Problem{Key: "EMAILCHECK_DNS_TIMEOUT", Value: c.Timeout.String(),
			Reason: "a lookup needs some time; the default is 2s"})
	}
	if c.CacheTTL < 0 {
		problems = append(problems, config.Problem{Key: "EMAILCHECK_CACHE_TTL", Value: c.CacheTTL.String(),
			Reason: "cannot be negative; 0 turns the cache off"})
	}
	if c.NegativeCacheTTL < 0 {
		problems = append(problems, config.Problem{Key: "EMAILCHECK_NEGATIVE_CACHE_TTL", Value: c.NegativeCacheTTL.String(),
			Reason: "cannot be negative; 0 turns it off"})
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}

// Options turns the configuration into the Checker's options, with resolver
// answering the lookups (nil for the system resolver).
func (c *Config) Options(resolver emailcheck.Resolver) emailcheck.Options {
	opts := emailcheck.Options{
		Allow:            c.Allow,
		Block:            c.Block,
		CheckMXHosts:     c.MXHosts,
		DisableDNS:       !c.DNS,
		Resolver:         resolver,
		Timeout:          c.Timeout,
		CacheTTL:         c.CacheTTL,
		NegativeCacheTTL: c.NegativeCacheTTL,
	}
	// Zero means off here and the default in Options, where negative is off.
	if opts.CacheTTL == 0 {
		opts.CacheTTL = -1
	}
	if opts.NegativeCacheTTL == 0 {
		opts.NegativeCacheTTL = -1
	}
	return opts
}
