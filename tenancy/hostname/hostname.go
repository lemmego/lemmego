// Package hostname turns a request's Host header into a surface and, when the
// host names a tenant, its slug.
//
// It is pure: no database, no cache, no HTTP. That is deliberate, because this
// is the function that decides whether a request is talking to the platform,
// to a customer's console, or to one tenant — and a decision that important
// should be exhaustively testable without a fixture.
package hostname

import (
	"errors"
	"fmt"
	"net"
	"strings"
)

// Surface is which of the application's faces a request arrived on.
type Surface uint8

const (
	SurfaceUnknown Surface = iota

	// SurfaceMarketing is the bare apex: example.com.
	SurfaceMarketing

	// SurfacePlatform is sys.example.com, for the people who run the
	// platform.
	SurfacePlatform

	// SurfaceConsole is app.example.com, where a customer signs in and
	// sees the tenants they own.
	SurfaceConsole

	// SurfaceTenant is acme.example.com: one tenant.
	SurfaceTenant

	// SurfaceNamed is a first-party subdomain the application serves itself,
	// such as affiliates.example.com; Result.Label says which. See
	// Config.Named.
	SurfaceNamed
)

func (s Surface) String() string {
	switch s {
	case SurfaceMarketing:
		return "marketing"
	case SurfacePlatform:
		return "platform"
	case SurfaceConsole:
		return "console"
	case SurfaceTenant:
		return "tenant"
	case SurfaceNamed:
		return "named"
	}
	return "unknown"
}

var (
	// ErrUnknownHost means the host is not this application's domain, or is
	// nested deeper than one label below it.
	ErrUnknownHost = errors.New("hostname: not this application's domain")

	// ErrReserved means the label is one nobody may register.
	ErrReserved = errors.New("hostname: reserved label")

	// ErrMalformed means the host could not be read as a hostname at all.
	ErrMalformed = errors.New("hostname: malformed host")
)

// Config is the one piece of deployment knowledge this package needs.
type Config struct {
	// AppDomain is the bare domain, no scheme and no port:
	// "example.localhost" in development, "example.com" in
	// production. It is the ONLY thing that differs between the two, which
	// is why there is no development branch anywhere below.
	AppDomain string

	// PlatformLabel and ConsoleLabel default to "sys" and "app".
	PlatformLabel string
	ConsoleLabel  string

	// Reserved labels nobody may register as a tenant.
	Reserved map[string]struct{}

	// Named are further first-party subdomain labels the application serves
	// itself — an affiliate programme, a status page. Each resolves to
	// SurfaceNamed with its label instead of being looked up as a tenant,
	// so it answers rather than 404s, and none can be registered as a
	// tenant slug.
	Named []string
}

func (c Config) platformLabel() string {
	if c.PlatformLabel == "" {
		return "sys"
	}
	return c.PlatformLabel
}

func (c Config) consoleLabel() string {
	if c.ConsoleLabel == "" {
		return "app"
	}
	return c.ConsoleLabel
}

// Result is what a host resolved to.
type Result struct {
	Surface Surface

	// Slug is the tenant label, set only for SurfaceTenant.
	Slug string

	// Label is the subdomain label, set only for SurfaceNamed.
	Label string
}

// Resolve reads a Host header.
//
// The port is stripped, so :8083 in development changes nothing.
func Resolve(rawHost string, cfg Config) (Result, error) {
	if cfg.AppDomain == "" {
		return Result{}, fmt.Errorf("%w: no app domain configured", ErrMalformed)
	}

	host, err := Normalize(rawHost)
	if err != nil {
		return Result{}, err
	}
	domain := strings.ToLower(strings.TrimSuffix(cfg.AppDomain, "."))

	if host == domain {
		return Result{Surface: SurfaceMarketing}, nil
	}

	// Both conditions are needed, and the second is the one that matters.
	//
	// A suffix test alone accepts evil.acme.example.com, and a naive
	// prefix-strip would then read the label as "evil.acme" — or, worse,
	// somebody "helpfully" takes the first label and serves acme's data to a
	// host acme does not control. Requiring exactly one more label than the
	// app domain refuses the whole shape.
	//
	// Comparing label DEPTH rather than string length is also what makes
	// example.localhost (2 labels) and example.com (2 labels) behave
	// identically, so there is no development special case to get wrong.
	if !strings.HasSuffix(host, "."+domain) {
		return Result{}, fmt.Errorf("%w: %q", ErrUnknownHost, host)
	}
	if labels(host) != labels(domain)+1 {
		return Result{}, fmt.Errorf("%w: %q is nested below %q", ErrUnknownHost, host, domain)
	}

	label := host[:len(host)-len(domain)-1]
	switch label {
	case cfg.platformLabel():
		return Result{Surface: SurfacePlatform}, nil
	case cfg.consoleLabel():
		return Result{Surface: SurfaceConsole}, nil
	}
	for _, named := range cfg.Named {
		if label == strings.ToLower(strings.TrimSpace(named)) {
			return Result{Surface: SurfaceNamed, Label: label}, nil
		}
	}
	if _, taken := cfg.Reserved[label]; taken {
		return Result{}, fmt.Errorf("%w: %q", ErrReserved, label)
	}

	// Deliberately NOT validated against the slug pattern here. A host that
	// looks like a slug but names no tenant is a 404 from the registry,
	// and the pattern is a rule about what may be *created*. Enforcing it in
	// two places means maintaining two copies that will one day disagree.
	return Result{Surface: SurfaceTenant, Slug: label}, nil
}

// Normalize lowercases a host, strips its port and root dot, and rejects
// anything that is not a hostname. Use it before looking up an exact custom
// host in a database so ports and DNS case cannot create separate tenants.
func Normalize(rawHost string) (string, error) {
	host := strings.TrimSpace(rawHost)
	if host == "" {
		return "", fmt.Errorf("%w: empty", ErrMalformed)
	}

	// SplitHostPort only succeeds when there is a port, and fails for a bare
	// host — so its error is not interesting, only its success.
	if stripped, _, err := net.SplitHostPort(host); err == nil && stripped != "" {
		host = stripped
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))

	// A trailing dot is legal in DNS and is stripped above; everything below
	// is not a hostname and has no business reaching tenant resolution.
	if host == "" || strings.ContainsAny(host, " \t/\\@_:?#") {
		return "", fmt.Errorf("%w: %q", ErrMalformed, rawHost)
	}
	if strings.Contains(host, "..") {
		return "", fmt.Errorf("%w: %q", ErrMalformed, rawHost)
	}
	return host, nil
}

func labels(host string) int { return strings.Count(host, ".") + 1 }

// DefaultReserved is a starting list of labels nobody may register.
//
// It is long on purpose. Each entry is either a surface we serve, a hostname
// somebody will expect to be ours, or a name that would let a tenant
// impersonate the platform in an email or a support conversation.
func DefaultReserved() map[string]struct{} {
	labels := []string{
		"www", "api", "app", "sys", "admin", "administrator", "root",
		"mail", "smtp", "imap", "pop", "mx", "ns", "ns1", "ns2", "dns",
		"static", "assets", "cdn", "img", "images", "media", "files",
		"download", "downloads", "upload", "uploads",
		"help", "support", "docs", "doc", "status", "blog", "news",
		"billing", "pay", "payment", "payments", "checkout", "invoice", "account", "accounts",
		"login", "logout", "signin", "signup", "register", "auth", "oauth", "sso", "saml",
		"webhook", "webhooks", "callback", "callbacks",
		"my", "me", "go", "dev", "develop", "staging", "stage", "test", "testing",
		"demo", "sandbox", "preview", "local", "localhost",
		"mobile", "ws", "wss", "socket", "sockets", "queue", "worker", "workers",
		"metrics", "health", "healthz", "grafana", "prometheus", "kibana",
		"security", "abuse", "postmaster", "hostmaster", "webmaster", "noc",
		"legal", "privacy", "terms", "trust", "noreply", "no-reply",
	}
	reserved := make(map[string]struct{}, len(labels))
	for _, label := range labels {
		reserved[label] = struct{}{}
	}
	return reserved
}

// ErrBadLabel means the label is not a usable subdomain label.
//
// Separate from ErrMalformed, which is about a whole host: this is the rule
// about what may be REGISTERED, and the caller wants to show it to somebody
// filling in a form.
var ErrBadLabel = errors.New("hostname: unusable tenant label")

// ValidateLabel reports whether a label may be registered as a tenant,
// and returns it in its canonical form.
//
// # Why this resolves rather than compares
//
// The second half of the check is not a list of forbidden names: it builds
// the host the label would answer on and asks Resolve what that host means.
// A label is registrable exactly when a host made from it resolves to a
// tenant with that slug.
//
// That makes creation and resolution the same code, which is the only way
// the two cannot drift. A hand-written copy of the rules would have to
// remember the reserved list, both surface labels, the label-depth rule and
// the normalisation — and the configured surface labels are the ones it
// would miss: set CONSOLE_LABEL=portal and "portal" must become
// unregistrable, because Resolve matches the surface labels before anything
// else and a tenant called portal would be a tenant nobody can reach.
//
// Resolve deliberately does NOT enforce the slug pattern — a host that looks
// like a slug but names no tenant is a 404 from the registry, not a
// malformed request — so the shape rule is applied here, where it belongs.
// It is the same rule as the CHECK constraint on the tenants table, and
// the application has a test that the two agree.
func ValidateLabel(raw string, cfg Config) (string, error) {
	label := strings.ToLower(strings.TrimSpace(raw))
	if !labelShape(label) {
		return "", fmt.Errorf(
			"%w: %q — 3 to 32 characters, lowercase letters, digits and hyphens, "+
				"starting and ending with a letter or a digit", ErrBadLabel, raw)
	}

	result, err := Resolve(label+"."+cfg.AppDomain, cfg)
	if err != nil {
		return "", err
	}
	if result.Surface != SurfaceTenant || result.Slug != label {
		// Reachable when the label is a configured surface label, which
		// Resolve answers before it ever considers a tenant.
		return "", fmt.Errorf("%w: %q is the %s surface", ErrReserved, label, result.Surface)
	}
	return label, nil
}

// labelShape is the registrable-slug rule, and it is deliberately the same
// expression as the tenants_slug_shape CHECK constraint:
//
//	^[a-z0-9]([a-z0-9-]{1,30})[a-z0-9]$
//
// Written as a loop rather than a regexp so this file keeps no dependency
// a hostname rule has no business having, and because the loop is what the
// error message above describes.
func labelShape(label string) bool {
	if len(label) < 3 || len(label) > 32 {
		return false
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-' && i > 0 && i < len(label)-1:
		default:
			return false
		}
	}
	return true
}
