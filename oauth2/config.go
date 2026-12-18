package oauth2

import (
	"fmt"
	"strings"
	"time"

	"lemmego.org/config"
)

// RevocationMode says how much work each authenticated request does to find
// out whether a token has been revoked.
type RevocationMode string

const (
	// RevocationAlways reads the token's row on every request. One indexed
	// primary-key lookup, and the only setting under which revoking a token
	// takes effect immediately.
	RevocationAlways RevocationMode = "always"

	// RevocationCached is meant to remember that a token was live for a
	// short while. No cache is implemented yet: it currently behaves exactly
	// like RevocationAlways, reading the row on every request.
	RevocationCached RevocationMode = "cached"

	// RevocationNever trusts the signature alone. Revoking a token then does
	// nothing until it expires; the only reason to choose this is a resource
	// server that cannot reach the database at all.
	RevocationNever RevocationMode = "never"
)

// Config is the resolved configuration.
type Config struct {
	RoutePrefix string
	Issuer      string
	Audience    string

	KeysPath  string
	KeyLength int

	AccessTokenTTL   time.Duration
	RefreshTokenTTL  time.Duration
	AuthCodeTTL      time.Duration
	DeviceCodeTTL    time.Duration
	PersonalTokenTTL time.Duration

	RequirePKCE     bool
	RefreshRotation bool

	// ReuseGracePeriod is how long after its rotation a refresh token
	// presented again is answered with a new pair instead of revoking its
	// family as reuse. Zero, the default, allows no grace. Only the immediate
	// predecessor of the family's live refresh token qualifies; see
	// RefreshTokens.
	ReuseGracePeriod time.Duration
	Revocation       RevocationMode

	SkipConsentForFirstParty bool
	LoginRoute               string

	// ManagementRoutes mounts the page where a signed-in user registers and
	// revokes their own clients. It lists only their own, so it needs no
	// administrator role — but an application that registers clients another
	// way, or shows them in its own interface, can turn it off.
	ManagementRoutes bool

	// LoopbackLocalhost accepts http://localhost redirect URIs as loopback
	// ones, including RFC 8252's any-port match at authorization time.
	//
	// It is off by default because RFC 8252 section 8.3 says to use the
	// literal addresses: "localhost" goes through the resolver, and a hosts
	// file or a DNS answer can point it elsewhere. Many native and CLI
	// clients register http://localhost regardless — the MCP clients among
	// them — so a server that has to accept them turns this on.
	LoopbackLocalhost bool

	// DefaultScopes is what an authorization request that names no scope
	// asks for. Left empty, such a request gets the client's registered
	// scopes, or none — as it always has. Clients that never send a scope,
	// which many MCP clients do not, need this to receive anything at all.
	DefaultScopes []string

	// DisableDeviceFlow unmounts the RFC 8628 device endpoints and drops
	// them from the discovery document. An application with no CLI or TV
	// clients has no use for a page that asks a signed-in user to type in a
	// code someone else gave them.
	DisableDeviceFlow bool

	// Scopes maps a scope to the description shown on the consent screen. A
	// scope absent from here is rejected rather than silently dropped, which
	// is what stops a client believing it has access it was never granted.
	Scopes map[string]string

	CORSOrigins     []string
	PruneAfterHours int
	TablePrefix     string

	// DeviceInterval is the minimum gap between device polls, in seconds.
	DeviceInterval int

	// Registration configures RFC 7591 dynamic client registration, which
	// is off unless enabled.
	Registration RegistrationConfig

	// audienceFromIssuer records that validate copied Audience from Issuer
	// rather than it being configured, so the default audience can follow a
	// per-request issuer instead of naming the configured one.
	audienceFromIssuer bool
}

// RegistrationConfig configures the RFC 7591 registration endpoint.
//
// The endpoint is unauthenticated by design — it is how a client the
// application has never heard of, such as an AI assistant connecting to an
// MCP server, gets a client id at all. So what it accepts is narrow: public
// clients by default, the authorization code and refresh grants only, scopes
// from the configured set, and nothing that is shown to a user as a link or
// an image.
type RegistrationConfig struct {
	// Enabled mounts {route_prefix}/register and advertises it as the
	// registration_endpoint.
	Enabled bool

	// Limit registrations per client IP in each Window. Zero means 20 an
	// hour; the endpoint is public, so it is never unlimited by default.
	Limit  int
	Window time.Duration

	// MaxRedirectURIs caps how many redirect URIs one client may register.
	// Zero means 5.
	MaxRedirectURIs int

	// UnusedClientTTL is how long a registered client that has never been
	// used survives Prune. Zero means 24 hours.
	UnusedClientTTL time.Duration

	// AllowConfidential lets a registrant ask for a client secret. Off, only
	// public clients ("none") are registered, which is what a native or
	// browser-based client is anyway.
	AllowConfidential bool
}

// DefaultConfig is what an application gets before it configures anything.
func DefaultConfig() Config {
	return Config{
		RoutePrefix:              "/oauth",
		KeysPath:                 "./storage/oauth",
		KeyLength:                2048,
		AccessTokenTTL:           time.Hour,
		RefreshTokenTTL:          14 * 24 * time.Hour,
		AuthCodeTTL:              60 * time.Second,
		DeviceCodeTTL:            10 * time.Minute,
		PersonalTokenTTL:         365 * 24 * time.Hour,
		RequirePKCE:              true,
		RefreshRotation:          true,
		ReuseGracePeriod:         0,
		Revocation:               RevocationAlways,
		SkipConsentForFirstParty: true,
		LoginRoute:               "/login",
		ManagementRoutes:         true,
		Scopes:                   map[string]string{},
		PruneAfterHours:          168,
		TablePrefix:              "oauth_",
		DeviceInterval:           5,
		Registration: RegistrationConfig{
			Limit:           20,
			Window:          time.Hour,
			MaxRedirectURIs: 5,
			UnusedClientTTL: 24 * time.Hour,
		},
	}
}

// ConfigFromEnv reads the authorization server's configuration from OAUTH_*,
// starting from DefaultConfig:
//
//	OAUTH_ROUTE_PREFIX, OAUTH_ISSUER, OAUTH_AUDIENCE, OAUTH_KEYS_PATH,
//	OAUTH_KEY_LENGTH, OAUTH_ACCESS_TOKEN_TTL, OAUTH_REFRESH_TOKEN_TTL,
//	OAUTH_AUTH_CODE_TTL, OAUTH_DEVICE_CODE_TTL, OAUTH_PERSONAL_TOKEN_TTL,
//	OAUTH_REQUIRE_PKCE, OAUTH_REFRESH_ROTATION, OAUTH_REUSE_GRACE_PERIOD,
//	OAUTH_REVOCATION (always, cached or never),
//	OAUTH_SKIP_FIRST_PARTY_CONSENT, OAUTH_LOGIN_ROUTE,
//	OAUTH_MANAGEMENT_ROUTES, OAUTH_LOOPBACK_LOCALHOST, OAUTH_DEFAULT_SCOPES,
//	OAUTH_DEVICE_FLOW, OAUTH_DEVICE_INTERVAL, OAUTH_CORS_ORIGINS,
//	OAUTH_PRUNE_AFTER_HOURS, OAUTH_TABLE_PREFIX, OAUTH_REGISTRATION_ENABLED,
//	OAUTH_REGISTRATION_LIMIT, OAUTH_REGISTRATION_WINDOW,
//	OAUTH_REGISTRATION_MAX_REDIRECT_URIS,
//	OAUTH_REGISTRATION_UNUSED_CLIENT_TTL and
//	OAUTH_REGISTRATION_ALLOW_CONFIDENTIAL.
//
// The TTLs and windows are durations with a unit ("1h", "336h", "60s").
// Scopes, the map of what the consent screen shows, is code: set it in the
// provider's Configure hook. The provider falls back to APP_URL for an
// issuer OAUTH_ISSUER does not name.
func ConfigFromEnv(env *config.Env) Config {
	cfg := DefaultConfig()
	cfg.RoutePrefix = env.String("OAUTH_ROUTE_PREFIX", cfg.RoutePrefix)
	cfg.Issuer = env.String("OAUTH_ISSUER", cfg.Issuer)
	cfg.Audience = env.String("OAUTH_AUDIENCE", cfg.Audience)
	cfg.KeysPath = env.String("OAUTH_KEYS_PATH", cfg.KeysPath)
	cfg.KeyLength = env.Int("OAUTH_KEY_LENGTH", cfg.KeyLength)

	cfg.AccessTokenTTL = env.Duration("OAUTH_ACCESS_TOKEN_TTL", cfg.AccessTokenTTL)
	cfg.RefreshTokenTTL = env.Duration("OAUTH_REFRESH_TOKEN_TTL", cfg.RefreshTokenTTL)
	cfg.AuthCodeTTL = env.Duration("OAUTH_AUTH_CODE_TTL", cfg.AuthCodeTTL)
	cfg.DeviceCodeTTL = env.Duration("OAUTH_DEVICE_CODE_TTL", cfg.DeviceCodeTTL)
	cfg.PersonalTokenTTL = env.Duration("OAUTH_PERSONAL_TOKEN_TTL", cfg.PersonalTokenTTL)

	cfg.RequirePKCE = env.Bool("OAUTH_REQUIRE_PKCE", cfg.RequirePKCE)
	cfg.RefreshRotation = env.Bool("OAUTH_REFRESH_ROTATION", cfg.RefreshRotation)
	cfg.ReuseGracePeriod = env.Duration("OAUTH_REUSE_GRACE_PERIOD", cfg.ReuseGracePeriod)
	cfg.Revocation = RevocationMode(env.OneOf("OAUTH_REVOCATION", string(cfg.Revocation),
		string(RevocationAlways), string(RevocationCached), string(RevocationNever)))

	cfg.SkipConsentForFirstParty = env.Bool("OAUTH_SKIP_FIRST_PARTY_CONSENT", cfg.SkipConsentForFirstParty)
	cfg.LoginRoute = env.String("OAUTH_LOGIN_ROUTE", cfg.LoginRoute)
	cfg.ManagementRoutes = env.Bool("OAUTH_MANAGEMENT_ROUTES", cfg.ManagementRoutes)
	cfg.LoopbackLocalhost = env.Bool("OAUTH_LOOPBACK_LOCALHOST", cfg.LoopbackLocalhost)
	if raw, ok := env.Lookup("OAUTH_DEFAULT_SCOPES"); ok {
		// Comma or space separated, as a scope parameter is.
		cfg.DefaultScopes = strings.Fields(strings.ReplaceAll(raw, ",", " "))
	}
	cfg.DisableDeviceFlow = !env.Bool("OAUTH_DEVICE_FLOW", !cfg.DisableDeviceFlow)
	cfg.DeviceInterval = env.Int("OAUTH_DEVICE_INTERVAL", cfg.DeviceInterval)
	cfg.CORSOrigins = env.List("OAUTH_CORS_ORIGINS", cfg.CORSOrigins)
	cfg.PruneAfterHours = env.Int("OAUTH_PRUNE_AFTER_HOURS", cfg.PruneAfterHours)
	cfg.TablePrefix = env.String("OAUTH_TABLE_PREFIX", cfg.TablePrefix)

	r := &cfg.Registration
	r.Enabled = env.Bool("OAUTH_REGISTRATION_ENABLED", r.Enabled)
	r.Limit = env.Int("OAUTH_REGISTRATION_LIMIT", r.Limit)
	r.Window = env.Duration("OAUTH_REGISTRATION_WINDOW", r.Window)
	r.MaxRedirectURIs = env.Int("OAUTH_REGISTRATION_MAX_REDIRECT_URIS", r.MaxRedirectURIs)
	r.UnusedClientTTL = env.Duration("OAUTH_REGISTRATION_UNUSED_CLIENT_TTL", r.UnusedClientTTL)
	r.AllowConfidential = env.Bool("OAUTH_REGISTRATION_ALLOW_CONFIDENTIAL", r.AllowConfidential)
	return cfg
}

// Validate reports a configuration the server cannot run with, every
// problem rather than the first, and normalizes what it accepts: the route
// prefix loses a trailing slash, a zero registration setting takes its
// default, and an empty Audience follows the Issuer.
func (cfg *Config) Validate() error {
	var problems config.Problems
	add := func(key, value, reason string) {
		problems = append(problems, config.Problem{Key: key, Value: value, Reason: reason})
	}
	switch {
	case !strings.HasPrefix(cfg.RoutePrefix, "/"):
		add("OAUTH_ROUTE_PREFIX", cfg.RoutePrefix, "must start with /")
	case cfg.RoutePrefix == "/":
		// A prefix of "/" would put /authorize at the application's root
		// and collide with its own routes.
		add("OAUTH_ROUTE_PREFIX", cfg.RoutePrefix, "must not be /; the endpoints need a prefix of their own")
	}
	if cfg.KeyLength < 2048 {
		add("OAUTH_KEY_LENGTH", fmt.Sprint(cfg.KeyLength), "RSA keys below 2048 bits are not accepted")
	}
	if !validTablePrefix(cfg.TablePrefix) {
		add("OAUTH_TABLE_PREFIX", cfg.TablePrefix, "must be letters, digits and underscores")
	}
	if cfg.AccessTokenTTL <= 0 {
		add("OAUTH_ACCESS_TOKEN_TTL", cfg.AccessTokenTTL.String(), "must be positive")
	}
	if cfg.AuthCodeTTL <= 0 {
		add("OAUTH_AUTH_CODE_TTL", cfg.AuthCodeTTL.String(), "must be positive")
	}
	switch cfg.Revocation {
	case RevocationAlways, RevocationCached, RevocationNever:
	case "":
		cfg.Revocation = RevocationAlways
	default:
		add("OAUTH_REVOCATION", string(cfg.Revocation), "not one of always, cached, never")
	}
	if len(problems) > 0 {
		return problems
	}

	cfg.RoutePrefix = strings.TrimRight(cfg.RoutePrefix, "/")
	if cfg.Scopes == nil {
		cfg.Scopes = map[string]string{}
	}
	if cfg.Registration.Limit == 0 {
		cfg.Registration.Limit = 20
	}
	if cfg.Registration.Window <= 0 {
		cfg.Registration.Window = time.Hour
	}
	if cfg.Registration.MaxRedirectURIs <= 0 {
		cfg.Registration.MaxRedirectURIs = 5
	}
	if cfg.Registration.UnusedClientTTL <= 0 {
		cfg.Registration.UnusedClientTTL = 24 * time.Hour
	}
	if cfg.Audience == "" {
		cfg.Audience = cfg.Issuer
		cfg.audienceFromIssuer = true
	}
	return nil
}

// validate is Validate for a Config built in code, as a test harness does.
func (cfg *Config) validate() error { return cfg.Validate() }

// URL builds an absolute URL for a path under the route prefix, which is what
// the discovery document advertises.
func (cfg *Config) URL(path string) string {
	return strings.TrimRight(cfg.Issuer, "/") + cfg.RoutePrefix + path
}

// RootURL builds an absolute URL for a path at the site root, which is where
// RFC 8414 requires the discovery document and the JWKS to live.
func (cfg *Config) RootURL(path string) string {
	return strings.TrimRight(cfg.Issuer, "/") + path
}
