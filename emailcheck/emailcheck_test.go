package emailcheck

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"lemmego.org/app"
)

// TestMain proves that importing the package does not build the list: no
// test has run yet, so only package initialisation could have built it.
func TestMain(m *testing.M) {
	if n := builtinLoads.Load(); n != 0 {
		fmt.Fprintf(os.Stderr, "the disposable list was built %d time(s) during package initialisation; it must wait for the first lookup\n", n)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// fakeResolver answers from maps. A name it has no answer for does not
// exist, as a real resolver reports NXDOMAIN.
type fakeResolver struct {
	mu    sync.Mutex
	mx    map[string][]*net.MX
	ip    map[string][]net.IPAddr
	mxErr map[string]error
	ipErr map[string]error
	calls map[string]int

	// hang makes every lookup wait for its context, as a resolver does
	// whose server never answers.
	hang      bool
	deadlines []time.Duration
}

func newFake() *fakeResolver {
	return &fakeResolver{
		mx:    map[string][]*net.MX{},
		ip:    map[string][]net.IPAddr{},
		mxErr: map[string]error{},
		ipErr: map[string]error{},
		calls: map[string]int{},
	}
}

func notFound(name string) error {
	return &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func (f *fakeResolver) record(ctx context.Context, kind, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[kind+":"+name]++
	if deadline, ok := ctx.Deadline(); ok {
		f.deadlines = append(f.deadlines, time.Until(deadline))
	} else {
		f.deadlines = append(f.deadlines, -1)
	}
}

func (f *fakeResolver) LookupMX(ctx context.Context, name string) ([]*net.MX, error) {
	f.record(ctx, "mx", name)
	if f.hang {
		<-ctx.Done()
		return nil, &net.DNSError{Err: ctx.Err().Error(), Name: name, IsTimeout: true}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.mxErr[name]; ok {
		return nil, err
	}
	if records, ok := f.mx[name]; ok {
		return records, nil
	}
	return nil, notFound(name)
}

func (f *fakeResolver) LookupIPAddr(ctx context.Context, name string) ([]net.IPAddr, error) {
	f.record(ctx, "ip", name)
	if f.hang {
		<-ctx.Done()
		return nil, &net.DNSError{Err: ctx.Err().Error(), Name: name, IsTimeout: true}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.ipErr[name]; ok {
		return nil, err
	}
	if addrs, ok := f.ip[name]; ok {
		return addrs, nil
	}
	return nil, notFound(name)
}

func (f *fakeResolver) count(kind, name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[kind+":"+name]
}

func (f *fakeResolver) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		n += c
	}
	return n
}

func mx(hosts ...string) []*net.MX {
	records := make([]*net.MX, len(hosts))
	for i, h := range hosts {
		records[i] = &net.MX{Host: h, Pref: uint16(10 * (i + 1))}
	}
	return records
}

func addr(ip string) []net.IPAddr { return []net.IPAddr{{IP: net.ParseIP(ip)}} }

// world is the DNS every rule test runs against.
func world() *fakeResolver {
	f := newFake()
	f.mx["gmail.com"] = mx("gmail-smtp-in.l.google.com.", "alt1.gmail-smtp-in.l.google.com.")
	f.mx["example.com"] = mx(".") // RFC 7505 null MX
	f.ip["example.com"] = addr("93.184.215.14")
	f.ip["a-only.test"] = addr("192.0.2.10")
	f.mx["empty.test"] = nil // exists, answers with no MX and no addresses
	f.ip["empty.test"] = nil
	f.mx["timeout.test"] = nil
	f.mxErr["timeout.test"] = &net.DNSError{Err: "i/o timeout", Name: "timeout.test", IsTimeout: true}
	f.mxErr["servfail.test"] = &net.DNSError{Err: "server misbehaving", Name: "servfail.test", IsTemporary: true}
	f.mxErr["offline.test"] = errors.New("dial udp: connect: network is unreachable")
	f.ipErr["mx-missing-a-timeout.test"] = &net.DNSError{Err: "i/o timeout", IsTimeout: true}
	f.mx["mixed-null.test"] = mx(".", "mx.mixed-null.test.")
	f.mx["mailinator.com"] = mx("mail.mailinator.com.")
	f.mx["fresh-alias.test"] = mx("mail2.mailinator.com.")
	f.mx["chat-alias.test"] = mx("email.chatgpt.org.uk.")
	f.mx["blocked-mx.test"] = mx("in.spamhost.test.")
	f.mx["workspace.test"] = mx("aspmx.l.google.com.")
	return f
}

type ruleCase struct {
	name    string
	opts    Options
	value   any
	rule    func(context.Context) func(any) (bool, string, error)
	wantKey string // "" means it passes
}

func TestRules(t *testing.T) {
	recv, notDisp := ReceivesMail, NotDisposable
	cases := []ruleCase{
		// ReceivesMail.
		{name: "a domain with MX records receives mail", value: "ada@gmail.com", rule: recv},
		{name: "a typo'd domain that does not exist does not", value: "ada@gmail.con", rule: recv, wantKey: KeyNoMail},
		{name: "NXDOMAIN does not", value: "ada@no-such-domain.test", rule: recv, wantKey: KeyNoMail},
		{name: "no MX but an A record receives mail at its own address", value: "ada@a-only.test", rule: recv},
		{name: "no MX and no address records does not", value: "ada@empty.test", rule: recv, wantKey: KeyNoMail},
		{name: "a null MX does not, even with an A record", value: "ada@example.com", rule: recv, wantKey: KeyNoMail},
		{name: "a null MX beside real records is ignored", value: "ada@mixed-null.test", rule: recv},
		{name: "a timeout fails open", value: "ada@timeout.test", rule: recv},
		{name: "SERVFAIL fails open", value: "ada@servfail.test", rule: recv},
		{name: "no network fails open", value: "ada@offline.test", rule: recv},
		{name: "a timeout on the address lookup fails open", value: "ada@mx-missing-a-timeout.test", rule: recv},
		{name: "DNS turned off passes everything", opts: Options{DisableDNS: true}, value: "ada@no-such-domain.test", rule: recv},
		{name: "upper case is normalised before the lookup", value: "ADA@GMAIL.COM", rule: recv},

		// NotDisposable, from the list.
		{name: "a permanent domain is not disposable", value: "ada@gmail.com", rule: notDisp},
		{name: "a listed domain is disposable", value: "ada@mailinator.com", rule: notDisp, wantKey: KeyDisposable},
		{name: "a subdomain of a listed domain is disposable", value: "ada@eu.mailinator.com", rule: notDisp, wantKey: KeyDisposable},
		{name: "a deep subdomain too", value: "ada@a.b.c.mailinator.com", rule: notDisp, wantKey: KeyDisposable},
		{name: "upper case is normalised", value: "Ada@MAILINATOR.COM", rule: notDisp, wantKey: KeyDisposable},
		{name: "a trailing dot is normalised", value: "ada@mailinator.com.", rule: notDisp, wantKey: KeyDisposable},
		{name: "an internationalised domain matches its punycode entry", value: "ada@dé.net", rule: notDisp, wantKey: KeyDisposable},
		{name: "an internationalised domain in upper case too", value: "ada@YAHÓO.COM", rule: notDisp, wantKey: KeyDisposable},
		{name: "Allow overrides the list", opts: Options{Allow: []string{"mailinator.com"}}, value: "ada@eu.mailinator.com", rule: notDisp},
		{name: "an Allow entry is normalised", opts: Options{Allow: []string{" Mailinator.COM. "}}, value: "ada@mailinator.com", rule: notDisp},
		{name: "Block adds a domain", opts: Options{Block: []string{"corp-temp.test"}}, value: "ada@corp-temp.test", rule: notDisp, wantKey: KeyDisposable},
		{name: "Block covers subdomains", opts: Options{Block: []string{"corp-temp.test"}}, value: "ada@x.corp-temp.test", rule: notDisp, wantKey: KeyDisposable},
		{name: "Allow wins over Block", opts: Options{Block: []string{"corp-temp.test"}, Allow: []string{"corp-temp.test"}}, value: "ada@corp-temp.test", rule: notDisp},

		// NotDisposable, from the mail servers.
		{name: "an unlisted alias on a listed service's MX is not caught without CheckMXHosts", value: "ada@fresh-alias.test", rule: notDisp},
		{name: "an alias whose MX is under a listed domain is disposable", opts: Options{CheckMXHosts: true}, value: "ada@fresh-alias.test", rule: notDisp, wantKey: KeyDisposable},
		{name: "an alias on a known disposable mail server is disposable", opts: Options{CheckMXHosts: true}, value: "ada@chat-alias.test", rule: notDisp, wantKey: KeyDisposable},
		{name: "an MX under a Block entry is disposable", opts: Options{CheckMXHosts: true, Block: []string{"spamhost.test"}}, value: "ada@blocked-mx.test", rule: notDisp, wantKey: KeyDisposable},
		{name: "a domain on a large provider's MX is not", opts: Options{CheckMXHosts: true}, value: "ada@workspace.test", rule: notDisp},
		{name: "Allow wins over the MX check", opts: Options{CheckMXHosts: true, Allow: []string{"fresh-alias.test"}}, value: "ada@fresh-alias.test", rule: notDisp},
		{name: "the MX check fails open", opts: Options{CheckMXHosts: true}, value: "ada@timeout.test", rule: notDisp},
		{name: "DNS turned off skips the MX check", opts: Options{CheckMXHosts: true, DisableDNS: true}, value: "ada@fresh-alias.test", rule: notDisp},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.opts.Resolver = world()
			ctx := WithChecker(context.Background(), New(tc.opts))
			ok, key, err := tc.rule(ctx)(tc.value)
			if err != nil {
				t.Fatalf("rule returned an error %v; the rules never do", err)
			}
			if tc.wantKey == "" {
				if !ok || key != "" {
					t.Errorf("rule failed with %q, want it to pass", key)
				}
				return
			}
			if ok || key != tc.wantKey {
				t.Errorf("rule = (%v, %q), want (false, %q)", ok, key, tc.wantKey)
			}
		})
	}
}

// Values that are not addresses are the other rules' business, and must not
// reach the resolver.
func TestRulesLeaveNonAddressesAlone(t *testing.T) {
	var nilString *string
	empty := ""
	for _, value := range []any{nil, "", "   ", "ada", "ada@", "@mailinator.com", 42, nilString, &empty, []string{"ada@mailinator.com"}} {
		f := world()
		ctx := WithChecker(context.Background(), New(Options{Resolver: f, CheckMXHosts: true}))
		for name, rule := range map[string]func(context.Context) func(any) (bool, string, error){"ReceivesMail": ReceivesMail, "NotDisposable": NotDisposable} {
			if ok, key, err := rule(ctx)(value); !ok || key != "" || err != nil {
				t.Errorf("%s(%#v) = (%v, %q, %v), want a pass", name, value, ok, key, err)
			}
		}
		if n := f.total(); n != 0 {
			t.Errorf("%#v reached the resolver %d time(s)", value, n)
		}
	}
	addr := "ada@mailinator.com"
	ctx := WithChecker(context.Background(), New(Options{Resolver: world()}))
	if ok, _, _ := NotDisposable(ctx)(&addr); ok {
		t.Error("a *string holding a disposable address passed")
	}
}

// Through the validator, as an application calls it: the messages render in
// English with no translator, and neither rule makes Err non-nil, because a
// failed lookup is not the reader's problem and is not reported as one.
func TestRulesThroughTheValidator(t *testing.T) {
	ctx := WithChecker(context.Background(), New(Options{Resolver: world()}))

	v := app.NewValidator()
	v.Field("email", "ada@mailinator.com").Required().Email().Check(NotDisposable(ctx)).Check(ReceivesMail(ctx))
	v.Field("other", "ada@example.com").Required().Email().Check(NotDisposable(ctx)).Check(ReceivesMail(ctx))
	v.Field("flaky", "ada@timeout.test").Check(ReceivesMail(ctx))

	if got := v.Errors["email"]; len(got) != 1 || got[0] != "Please use a permanent email address" {
		t.Errorf("email errors = %q, want the disposable message alone", got)
	}
	if got := v.Errors["other"]; len(got) != 1 || got[0] != "This email domain doesn't receive mail" {
		t.Errorf("other errors = %q, want the no-mail message alone", got)
	}
	if got := v.Errors["flaky"]; len(got) != 0 {
		t.Errorf("a failed lookup recorded %q", got)
	}
	if err := v.Err(); err != nil {
		t.Errorf("Err() = %v, want nil", err)
	}

	builtin := app.BuiltinValidationMessages()
	for _, key := range []string{KeyDisposable, KeyNoMail} {
		if _, ok := builtin[key]; !ok {
			t.Errorf("%s is not in the framework's validation catalogue, so it would render as the raw key", key)
		}
	}
}

func TestDomain(t *testing.T) {
	for in, want := range map[string]string{
		"ada@example.com":       "example.com",
		"Ada@Example.COM":       "example.com",
		" ada@example.com. ":    "example.com",
		"example.com":           "example.com",
		"a@b@example.com":       "example.com",
		"ada@bücher.de":         "xn--bcher-kva.de",
		"ada@BÜCHER.DE":         "xn--bcher-kva.de",
		"ada@xn--bcher-kva.de":  "xn--bcher-kva.de",
		"ada@mail_relay.test":   "mail_relay.test",
		"ada@sub.example.co.uk": "sub.example.co.uk",
	} {
		if got, ok := Domain(in); !ok || got != want {
			t.Errorf("Domain(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "ada@", "ada@.", "ada@.example.com", "ada@exa..mple.com", "ada@exa mple.com", "ada@[192.0.2.1]", "ada@exa!mple.com"} {
		if got, ok := Domain(in); ok {
			t.Errorf("Domain(%q) = %q, want no domain", in, got)
		}
	}
}

func TestADisposableDomainIsNeverAskedAbout(t *testing.T) {
	f := world()
	c := New(Options{Resolver: f, CheckMXHosts: true})
	if !c.Disposable(context.Background(), "ada@mailinator.com") {
		t.Fatal("mailinator.com is not disposable")
	}
	if n := f.total(); n != 0 {
		t.Errorf("a listed domain cost %d DNS lookups; the list answers it", n)
	}
	if c.DisposableDomain("gmail.com") || !c.DisposableDomain("MAILINATOR.com") {
		t.Error("DisposableDomain disagrees with the list")
	}
}

func TestPositiveAnswersAreCached(t *testing.T) {
	f := world()
	c := New(Options{Resolver: f})
	now := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return now }
	ctx := context.Background()

	for range 3 {
		if !c.ReceivesMail(ctx, "ada@gmail.com") {
			t.Fatal("gmail.com does not receive mail")
		}
	}
	if n := f.count("mx", "gmail.com"); n != 1 {
		t.Errorf("three checks made %d MX lookups, want 1", n)
	}

	now = now.Add(DefaultCacheTTL - time.Second)
	c.ReceivesMail(ctx, "ada@gmail.com")
	if n := f.count("mx", "gmail.com"); n != 1 {
		t.Errorf("a check inside the TTL looked up again (%d lookups)", n)
	}
	now = now.Add(2 * time.Second)
	c.ReceivesMail(ctx, "ada@gmail.com")
	if n := f.count("mx", "gmail.com"); n != 2 {
		t.Errorf("a check after the TTL made %d lookups in all, want 2", n)
	}
}

func TestNegativeAnswersAreCachedForLess(t *testing.T) {
	f := world()
	c := New(Options{Resolver: f})
	now := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return now }
	ctx := context.Background()

	c.ReceivesMail(ctx, "ada@no-such-domain.test")
	c.ReceivesMail(ctx, "ada@no-such-domain.test")
	if n := f.count("mx", "no-such-domain.test"); n != 1 {
		t.Errorf("two checks of a missing domain made %d MX lookups, want 1", n)
	}
	now = now.Add(DefaultNegativeCacheTTL + time.Second)
	if c.ReceivesMail(ctx, "ada@no-such-domain.test") {
		t.Error("a missing domain receives mail after its cache entry expired")
	}
	if n := f.count("mx", "no-such-domain.test"); n != 2 {
		t.Errorf("a check after the negative TTL made %d lookups in all, want 2", n)
	}
}

func TestFailedLookupsAreNotCached(t *testing.T) {
	f := world()
	c := New(Options{Resolver: f})
	for range 3 {
		if !c.ReceivesMail(context.Background(), "ada@servfail.test") {
			t.Fatal("SERVFAIL did not fail open")
		}
	}
	if n := f.count("mx", "servfail.test"); n != 3 {
		t.Errorf("three checks during an outage made %d lookups; a failure must not be remembered", n)
	}
	if n := c.cache.size(); n != 0 {
		t.Errorf("the cache holds %d entries after only failed lookups", n)
	}
}

func TestANegativeTTLTurnsTheCacheOff(t *testing.T) {
	f := world()
	c := New(Options{Resolver: f, CacheTTL: -1, NegativeCacheTTL: -1})
	for range 2 {
		c.ReceivesMail(context.Background(), "ada@gmail.com")
		c.ReceivesMail(context.Background(), "ada@no-such-domain.test")
	}
	if a, b := f.count("mx", "gmail.com"), f.count("mx", "no-such-domain.test"); a != 2 || b != 2 {
		t.Errorf("with caching off: %d and %d lookups, want 2 each", a, b)
	}
}

// The MX check and ReceivesMail ask the same question, so a form that uses
// both rules looks the domain up once.
func TestTheMXCheckSharesTheCacheWithReceivesMail(t *testing.T) {
	f := world()
	c := New(Options{Resolver: f, CheckMXHosts: true})
	ctx := context.Background()
	if c.Disposable(ctx, "ada@gmail.com") {
		t.Fatal("gmail.com is disposable")
	}
	if !c.ReceivesMail(ctx, "ada@gmail.com") {
		t.Fatal("gmail.com does not receive mail")
	}
	if n := f.count("mx", "gmail.com"); n != 1 {
		t.Errorf("both rules made %d MX lookups, want 1", n)
	}
}

func TestTheCacheIsBounded(t *testing.T) {
	cache := newDNSCache(10)
	now := time.Unix(1_800_000_000, 0)
	for i := range 25 {
		cache.put(fmt.Sprintf("d%d.test", i), mailInfo{verdict: receives}, now, now.Add(time.Hour))
		if n := cache.size(); n > 10 {
			t.Fatalf("after %d puts the cache holds %d entries, more than its bound of 10", i+1, n)
		}
	}
	if _, ok := cache.get("d24.test", now); !ok {
		t.Error("the newest entry was evicted")
	}
}

// A resolver that never answers is cut off at the Checker's timeout, and the
// address passes.
func TestALookupIsBoundedByTheTimeout(t *testing.T) {
	f := world()
	f.hang = true
	c := New(Options{Resolver: f, Timeout: 50 * time.Millisecond})

	start := time.Now()
	if !c.ReceivesMail(context.Background(), "ada@gmail.com") {
		t.Error("a hung lookup failed the address; it must fail open")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("a hung lookup took %v; the timeout is 50ms", elapsed)
	}
	if len(f.deadlines) == 0 || f.deadlines[0] < 0 || f.deadlines[0] > 50*time.Millisecond {
		t.Errorf("the resolver saw deadlines %v, want one within 50ms", f.deadlines)
	}
	if n := c.cache.size(); n != 0 {
		t.Error("a timed-out lookup was cached")
	}
}

// The default timeout applies when the caller gives none, and a shorter
// deadline on the caller's context is kept.
func TestTheLookupHonoursTheCallersDeadline(t *testing.T) {
	f := world()
	c := New(Options{Resolver: f})
	c.ReceivesMail(context.Background(), "ada@gmail.com")
	if d := f.deadlines[0]; d <= 0 || d > DefaultTimeout {
		t.Errorf("with no deadline of its own the lookup had %v, want at most %v", d, DefaultTimeout)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	c.ReceivesMail(ctx, "ada@a-only.test")
	if d := f.deadlines[len(f.deadlines)-1]; d <= 0 || d > 20*time.Millisecond {
		t.Errorf("under a 20ms request deadline the lookup had %v", d)
	}
}

// A request whose client has gone away is cancelled. Its lookup is not
// attempted against the network, it passes, and it is not remembered.
func TestACancelledContextFailsOpenAndIsNotCached(t *testing.T) {
	f := world()
	c := New(Options{Resolver: f})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if !c.ReceivesMail(ctx, "ada@no-such-domain.test") {
		t.Error("a cancelled lookup failed the address")
	}
	if n := c.cache.size(); n != 0 {
		t.Error("a cancelled lookup was cached")
	}
	if c.ReceivesMail(context.Background(), "ada@no-such-domain.test") {
		t.Error("after the cancelled check, a live one passed a missing domain")
	}
}

func TestFromAndWithChecker(t *testing.T) {
	if From(context.Background()) != Default() || From(nil) != Default() {
		t.Error("a context with no Checker does not get Default")
	}
	c := New(Options{})
	if From(WithChecker(context.Background(), c)) != c {
		t.Error("WithChecker's Checker is not the one From returns")
	}
	key, value := ContextEntry(c)
	if From(context.WithValue(context.Background(), key, value)) != c {
		t.Error("ContextEntry's key and value do not make c the context's Checker")
	}
}

// Building a Checker, which is all the provider does at boot, must not build
// the list. The first lookup builds it, once.
func TestTheListIsBuiltOnFirstUseOnly(t *testing.T) {
	resetBuiltin()
	before := builtinLoads.Load()

	c := New(Options{Allow: []string{"a.test"}, Block: []string{"b.test"}, CheckMXHosts: true, Resolver: world()})
	_ = Default()
	_ = From(WithChecker(context.Background(), c))
	_, _ = ContextEntry(c)
	_, _ = Domain("ada@example.com")
	c.ReceivesMail(context.Background(), "ada@gmail.com")
	if n := builtinLoads.Load() - before; n != 0 {
		t.Fatalf("the list was built %d time(s) before any disposable lookup", n)
	}

	c.DisposableDomain("mailinator.com")
	New(Options{}).Disposable(context.Background(), "ada@gmail.com")
	if n := builtinLoads.Load() - before; n != 1 {
		t.Errorf("the list was built %d times, want once for the process", n)
	}
}

func TestTheEmbeddedListIsTheRealOne(t *testing.T) {
	set := builtinDomains()
	if len(set) < 10000 {
		t.Fatalf("the embedded list has %d domains, which is too few to be the real list", len(set))
	}
	for domain := range set {
		if got, ok := Domain(domain); !ok || got != domain {
			t.Errorf("the entry %q is not in normalised form (%q, %v); regenerate the list", domain, got, ok)
		}
	}
}

// TestAgainstRealDNS checks the rules against the live DNS. It is skipped
// unless LEMMEGO_EMAILCHECK_LIVE=1, because a suite must not depend on the
// network.
func TestAgainstRealDNS(t *testing.T) {
	if os.Getenv("LEMMEGO_EMAILCHECK_LIVE") != "1" {
		t.Skip("set LEMMEGO_EMAILCHECK_LIVE=1 to check against the live DNS")
	}
	c := New(Options{CheckMXHosts: true, Timeout: 5 * time.Second})
	ctx := context.Background()
	for address, want := range map[string]bool{
		"ada@gmail.com":              true,
		"ada@example.com":            false, // null MX
		"ada@no-such-domain.invalid": false, // RFC 2606: never exists
	} {
		if got := c.ReceivesMail(ctx, address); got != want {
			t.Errorf("ReceivesMail(%q) = %v, want %v", address, got, want)
		}
	}
	if c.Disposable(ctx, "ada@gmail.com") || !c.Disposable(ctx, "ada@mailinator.com") {
		t.Error("Disposable disagrees with the live DNS")
	}
}
