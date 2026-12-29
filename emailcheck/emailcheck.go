// Package emailcheck answers two questions about an email address that its
// shape cannot: whether it belongs to a disposable (throwaway) mail service,
// and whether its domain can receive mail at all.
//
// Both are validation rules for the validator's Check:
//
//	v.Field("email", i.Email).Required().Email().
//	    Check(emailcheck.NotDisposable(c)).
//	    Check(emailcheck.ReceivesMail(c))
//
// NotDisposable looks the domain, and every parent of it, up in a list of
// disposable domains embedded in the package, taken from the open
// disposable-email-domains project (CC0; see disposable_domains_LICENSE.txt).
// It does no I/O unless Options.CheckMXHosts asks it to look up the domain's
// mail servers too.
//
// ReceivesMail looks up the domain's MX records, and its A and AAAA records
// when there are none, because a domain without MX records receives mail at
// its own address (RFC 5321, section 5.1). A domain that does not exist, one
// with neither kind of record, and one that publishes a null MX (RFC 7505)
// fail. A lookup that cannot be answered — a timeout, a refused or failed
// query, no network — passes and is logged at debug level: a DNS hiccup must
// never stop somebody signing up.
//
// A Checker holds the options, the resolver and a small cache of DNS answers.
// The rules use the one the context carries — the one the provider in
// emailcheck/provider registers for the application, or one a test put there
// with WithChecker — and otherwise Default, which has default options.
//
// The package imports the standard library, golang.org/x/net/idna and
// lemmego.org/ctxkey only, and building the list is deferred to the first
// lookup, so importing it costs neither a framework nor any start-up time.
package emailcheck

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/net/idna"
	"lemmego.org/ctxkey"
)

// The message keys the rules report. Both are in the framework's validation
// catalogue, so they render in English with no setup and translate like
// every other rule's message.
const (
	// KeyDisposable is reported by NotDisposable: "Please use a permanent
	// email address".
	KeyDisposable = "validation.email_not_disposable"
	// KeyNoMail is reported by ReceivesMail: "This email domain doesn't
	// receive mail".
	KeyNoMail = "validation.email_receives_mail"
)

// Defaults for the Options fields left at zero.
const (
	DefaultTimeout          = 2 * time.Second
	DefaultCacheTTL         = time.Hour
	DefaultNegativeCacheTTL = 10 * time.Minute

	// defaultCacheSize bounds the DNS cache. Each entry is a domain and its
	// mail servers, so this is a few megabytes at most.
	defaultCacheSize = 10000
)

// Options configures a Checker. The zero value is usable: the built-in list,
// no mail-server check, the system resolver, a two-second lookup timeout and
// the default cache lifetimes.
type Options struct {
	// Allow lists domains that are never disposable, each with its
	// subdomains. Allow wins over the built-in list, Block and the
	// mail-server check.
	Allow []string

	// Block adds domains to the built-in list, each with its subdomains.
	// With CheckMXHosts, a domain whose mail servers are under a blocked
	// domain is disposable too.
	Block []string

	// CheckMXHosts makes NotDisposable and Disposable look up the domain's
	// MX records and treat it as disposable when a mail server belongs to a
	// disposable service: when the server's host name, or a parent of it, is
	// on the list (or in Block), or is one of the services' known mail
	// servers. It catches a new alias domain of a known service before the
	// list does. It costs one DNS lookup per domain, shared with ReceivesMail
	// through the cache, and fails open like ReceivesMail.
	CheckMXHosts bool

	// DisableDNS turns every lookup off: ReceivesMail passes every address
	// and CheckMXHosts is ignored. For tests and offline development.
	DisableDNS bool

	// Resolver answers the DNS queries. Nil means net.DefaultResolver.
	Resolver Resolver

	// Timeout bounds the lookups for one domain, within whatever deadline
	// the context already has. Zero means DefaultTimeout.
	Timeout time.Duration

	// CacheTTL is how long a domain that receives mail is remembered. Zero
	// means DefaultCacheTTL; negative turns the cache off.
	CacheTTL time.Duration

	// NegativeCacheTTL is how long a domain that does not receive mail is
	// remembered. Zero means DefaultNegativeCacheTTL; negative turns caching
	// of those answers off. A lookup that failed is never cached.
	NegativeCacheTTL time.Duration

	// Logger receives the debug line for a lookup that failed open. Nil
	// means slog.Default() at the time of the lookup.
	Logger *slog.Logger
}

// Checker answers whether an address is disposable and whether its domain
// receives mail. It is safe for concurrent use; build one with New and keep
// it, because its cache is what makes a second lookup of a domain free.
type Checker struct {
	allow        map[string]struct{}
	block        map[string]struct{}
	checkMXHosts bool
	dns          bool

	resolver    Resolver
	timeout     time.Duration
	ttl         time.Duration
	negativeTTL time.Duration
	logger      *slog.Logger

	cache *dnsCache
	now   func() time.Time
}

// New returns a Checker with opts. It does not load the built-in list: that
// happens once per process, on the first lookup that needs it.
//
// An Allow or Block entry that is not a domain is ignored; the provider's
// configuration reports one as a boot problem instead.
func New(opts Options) *Checker {
	c := &Checker{
		allow:        domainSet(opts.Allow),
		block:        domainSet(opts.Block),
		checkMXHosts: opts.CheckMXHosts,
		dns:          !opts.DisableDNS,
		resolver:     opts.Resolver,
		timeout:      opts.Timeout,
		ttl:          opts.CacheTTL,
		negativeTTL:  opts.NegativeCacheTTL,
		logger:       opts.Logger,
		now:          time.Now,
	}
	if c.resolver == nil {
		c.resolver = systemResolver()
	}
	if c.timeout <= 0 {
		c.timeout = DefaultTimeout
	}
	if c.ttl == 0 {
		c.ttl = DefaultCacheTTL
	}
	if c.negativeTTL == 0 {
		c.negativeTTL = DefaultNegativeCacheTTL
	}
	c.cache = newDNSCache(defaultCacheSize)
	return c
}

func domainSet(domains []string) map[string]struct{} {
	set := make(map[string]struct{}, len(domains))
	for _, entry := range domains {
		if domain, ok := Domain(entry); ok {
			set[domain] = struct{}{}
		}
	}
	return set
}

var defaultChecker = sync.OnceValue(func() *Checker { return New(Options{}) })

// Default returns the process-wide Checker with default options, which the
// rules use for a context that carries no other.
func Default() *Checker { return defaultChecker() }

var contextKey = ctxkey.New("emailcheck.Checker")

// ContextEntry is the context key and value that make c the Checker of every
// context carrying them. The provider wires it into every context the
// application hands out:
//
//	p.SetContextValue(emailcheck.ContextEntry(checker))
func ContextEntry(c *Checker) (*ctxkey.Key, any) { return contextKey, c }

// WithChecker returns a context whose rules use c, for a test that wants a
// fake resolver or a handler that wants different options for one form.
func WithChecker(ctx context.Context, c *Checker) context.Context {
	return context.WithValue(ctx, contextKey, c)
}

// From returns the Checker ctx carries, or Default when it carries none.
func From(ctx context.Context) *Checker {
	if ctx != nil {
		if c, ok := ctx.Value(contextKey).(*Checker); ok && c != nil {
			return c
		}
	}
	return Default()
}

// Domain returns the normalised domain of an email address, or of a bare
// domain: the part after the last "@", trimmed, without a trailing dot, in
// lower case, and an internationalised name in its ASCII (punycode) form, so
// "Ada@Bücher.DE" gives "xn--bcher-kva.de". It reports false when nothing
// usable is left.
func Domain(address string) (string, bool) {
	domain := address
	if at := strings.LastIndexByte(address, '@'); at >= 0 {
		domain = address[at+1:]
	}
	domain = strings.TrimSuffix(strings.TrimSpace(domain), ".")
	if domain == "" {
		return "", false
	}
	if !isASCII(domain) {
		ascii, err := idna.Lookup.ToASCII(domain)
		if err != nil {
			return "", false
		}
		domain = ascii
	}
	domain = strings.ToLower(domain)
	if !isHostname(domain) {
		return "", false
	}
	return domain, true
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// isHostname reports whether s, already in lower case, is dot-separated
// labels of letters, digits, hyphens and underscores, none of them empty.
func isHostname(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	label := 0
	for i := 0; i < len(s); i++ {
		switch b := s[i]; {
		case b == '.':
			if label == 0 {
				return false
			}
			label = 0
		case b >= 'a' && b <= 'z', b >= '0' && b <= '9', b == '-', b == '_':
			label++
			if label > 63 {
				return false
			}
		default:
			return false
		}
	}
	return label > 0
}

// DisposableDomain reports whether domain (or an address) is on the list —
// the built-in list or Block, and not in Allow — matching the domain and
// every parent of it, so "eu.mailinator.com" is disposable because
// "mailinator.com" is. It does no I/O.
func (c *Checker) DisposableDomain(domain string) bool {
	d, ok := Domain(domain)
	if !ok {
		return false
	}
	return !c.allowed(d) && c.listed(d)
}

// Disposable reports whether address (or a bare domain) is disposable: on
// the list, as DisposableDomain decides, or, with CheckMXHosts, served by a
// disposable service's mail servers. A lookup that fails counts as not
// disposable.
func (c *Checker) Disposable(ctx context.Context, address string) bool {
	d, ok := Domain(address)
	if !ok || c.allowed(d) {
		return false
	}
	if c.listed(d) {
		return true
	}
	if !c.checkMXHosts || !c.dns {
		return false
	}
	for _, host := range c.lookup(ctx, d).hosts {
		if c.disposableHost(host) {
			return true
		}
	}
	return false
}

// ReceivesMail reports whether address's domain (or a bare domain) can
// receive mail: it has an MX record other than a null MX, or no MX records
// and an A or AAAA record. A lookup that fails counts as receiving mail; an
// address with no usable domain does not.
func (c *Checker) ReceivesMail(ctx context.Context, address string) bool {
	d, ok := Domain(address)
	if !ok {
		return false
	}
	if !c.dns {
		return true
	}
	return c.lookup(ctx, d).verdict != noMail
}

// allowed reports whether d or a parent of it is in Allow.
func (c *Checker) allowed(d string) bool {
	if len(c.allow) == 0 {
		return false
	}
	return matchesSuffix(d, func(name string) bool {
		_, ok := c.allow[name]
		return ok
	})
}

// listed reports whether d or a parent of it is in Block or the built-in list.
func (c *Checker) listed(d string) bool {
	set := builtinDomains()
	return matchesSuffix(d, func(name string) bool {
		if _, ok := c.block[name]; ok {
			return true
		}
		_, ok := set[name]
		return ok
	})
}

// disposableHost reports whether a mail server belongs to a disposable
// service: its name or a parent is listed, or it is a known server of one.
func (c *Checker) disposableHost(host string) bool {
	if c.listed(host) {
		return true
	}
	return matchesSuffix(host, func(name string) bool {
		_, ok := disposableMXHosts[name]
		return ok
	})
}

// matchesSuffix calls match with d and with each parent of it — for
// "a.b.example.com", "b.example.com", "example.com" and "com" — and reports
// whether any matched. It allocates nothing: every name is a slice of d.
func matchesSuffix(d string, match func(string) bool) bool {
	for name := d; name != ""; {
		if match(name) {
			return true
		}
		dot := strings.IndexByte(name, '.')
		if dot < 0 {
			return false
		}
		name = name[dot+1:]
	}
	return false
}
