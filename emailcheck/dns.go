package emailcheck

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"
)

// Resolver answers the two DNS questions a Checker asks. *net.Resolver
// satisfies it, and net.DefaultResolver is what a Checker uses when
// Options.Resolver is nil.
//
// A Resolver reports a name that does not exist, or that has no records of
// the type asked for, as a *net.DNSError with IsNotFound set, or as an empty
// answer with a nil error. Any other error — a timeout, a refused or failed
// query, a cancelled context — is a lookup that could not be answered, and
// the Checker fails open on it.
type Resolver interface {
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

func systemResolver() Resolver { return net.DefaultResolver }

// verdict is what DNS said about a domain.
type verdict uint8

const (
	// unknown: the lookup could not be answered. Never cached.
	unknown verdict = iota
	// receives: an MX record, or no MX record and an address record.
	receives
	// noMail: no such domain, a null MX, or neither kind of record.
	noMail
)

// mailInfo is a domain's verdict and, when it has MX records, its mail
// servers' host names, normalised.
type mailInfo struct {
	verdict verdict
	hosts   []string
}

// lookup answers from the cache or asks the resolver, bounded by the
// Checker's timeout within ctx's own deadline.
func (c *Checker) lookup(ctx context.Context, domain string) mailInfo {
	now := c.now()
	if info, ok := c.cache.get(domain, now); ok {
		return info
	}
	if ctx == nil {
		ctx = context.Background()
	}
	lookupCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	info, err := c.resolve(lookupCtx, domain)
	switch {
	case err != nil:
		c.log().DebugContext(ctx, "emailcheck: DNS lookup failed; treating the domain as able to receive mail",
			"domain", domain, "error", err)
	case info.verdict == receives && c.ttl > 0:
		c.cache.put(domain, info, now, now.Add(c.ttl))
	case info.verdict == noMail && c.negativeTTL > 0:
		c.cache.put(domain, info, now, now.Add(c.negativeTTL))
	}
	return info
}

// resolve asks for MX records and, when there are none, for address records
// (RFC 5321 section 5.1's implicit MX). An error means the answer is unknown.
func (c *Checker) resolve(ctx context.Context, domain string) (mailInfo, error) {
	records, err := c.resolver.LookupMX(ctx, domain)
	if len(records) > 0 {
		// LookupMX returns the records it could read alongside an error for
		// the ones it could not, so the records it has are the answer.
		hosts := make([]string, 0, len(records))
		for _, mx := range records {
			if mx == nil {
				continue
			}
			host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(mx.Host), "."))
			if host == "" {
				// A null MX, "0 .": the domain says it accepts no mail
				// (RFC 7505). Alone it is the answer; beside real records it
				// is a mistake, and the real records win.
				continue
			}
			hosts = append(hosts, host)
		}
		if len(hosts) == 0 {
			return mailInfo{verdict: noMail}, nil
		}
		return mailInfo{verdict: receives, hosts: hosts}, nil
	}
	if err != nil && !isNotFound(err) {
		return mailInfo{}, err
	}

	addrs, err := c.resolver.LookupIPAddr(ctx, domain)
	if len(addrs) > 0 {
		return mailInfo{verdict: receives}, nil
	}
	if err != nil && !isNotFound(err) {
		return mailInfo{}, err
	}
	return mailInfo{verdict: noMail}, nil
}

// isNotFound reports whether err says the name, or the record asked for,
// does not exist — the one lookup error that is an answer.
func isNotFound(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

func (c *Checker) log() *slog.Logger {
	if c.logger != nil {
		return c.logger
	}
	return slog.Default()
}

// dnsCache remembers answers per domain until they expire. It is bounded:
// when full it drops what has expired and, if that is not enough, an
// arbitrary tenth of what is left.
type dnsCache struct {
	mu      sync.Mutex
	entries map[string]cacheEntry
	max     int
}

type cacheEntry struct {
	info    mailInfo
	expires time.Time
}

func newDNSCache(max int) *dnsCache {
	return &dnsCache{entries: make(map[string]cacheEntry), max: max}
}

func (d *dnsCache) get(domain string, now time.Time) (mailInfo, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.entries[domain]
	if !ok {
		return mailInfo{}, false
	}
	if !now.Before(entry.expires) {
		delete(d.entries, domain)
		return mailInfo{}, false
	}
	return entry.info, true
}

func (d *dnsCache) put(domain string, info mailInfo, now, expires time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, exists := d.entries[domain]; !exists && len(d.entries) >= d.max {
		d.evict(now)
	}
	d.entries[domain] = cacheEntry{info: info, expires: expires}
}

// evict makes room. The caller holds the lock.
func (d *dnsCache) evict(now time.Time) {
	for domain, entry := range d.entries {
		if !now.Before(entry.expires) {
			delete(d.entries, domain)
		}
	}
	excess := len(d.entries) - d.max + d.max/10 + 1
	for domain := range d.entries {
		if excess <= 0 {
			break
		}
		delete(d.entries, domain)
		excess--
	}
}

func (d *dnsCache) size() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.entries)
}
