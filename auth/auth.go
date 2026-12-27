package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"lemmego.org/app"
	"lemmego.org/db"
	"lemmego.org/session"
)

var (
	ErrUsernameMismatch    = errors.New("username mismatch")
	ErrPasswordMismatch    = errors.New("password mismatch")
	ErrJwtCouldNotBeSigned = errors.New("jwt could not be signed")
	ErrMissingUserID       = errors.New("auth: the user has no identifier")
)

// Opts is what only code can say about authentication: how an id becomes a
// user, the claims a JWT carries, and social sign-in. What a deployment
// decides — the JWT secret and lifetime, the login and home routes, the
// application's URL, whether sessions take part — is *auth.Config, read from
// the environment and changed with the provider's Configure hook.
type Opts struct {
	// JwtClaims are added to every JWT this provider mints. "sub" is
	// ignored: it identifies the user and is always the user's id.
	JwtClaims jwt.MapClaims

	// UserLoader turns the id a verified credential carries into the
	// application's own user.
	//
	// Deprecated: set Provider.Users, such as ormauth.Users[models.User]();
	// a UserLoader is used through LoaderUsers, which cannot sign anybody in
	// with Attempt. Removed in v0.9.0.
	UserLoader UserLoader

	// SocialProviders are the identity providers to offer, such as
	// auth/social/github. Empty means no social sign-in, and the routes are
	// not mounted.
	SocialProviders []SocialProvider

	// SocialStore resolves the store this package reaches the application's
	// users through. Required when SocialProviders is not empty.
	//
	// A function rather than a value, for the same reason UserLoader takes an
	// app.Context: LoadProviders runs before the container exists, so a store
	// that needs the database connection cannot be built at the point the
	// options are written. This is called once, during Provide, which is the
	// first moment the container can answer.
	SocialStore func(a app.App) SocialStore

	// LinkPolicy decides what happens when a provider returns an email that
	// already has an account. The zero value is LinkVerifiedOnly, which is
	// the only one of the three that is safe on its own.
	LinkPolicy LinkPolicy
}

type Provider struct {
	// Configure changes the auth configuration after it is read from the
	// environment and before it is validated:
	//
	//	&auth.Provider{Configure: func(cfg *auth.Config, c *app.ConfigContext) {
	//	    cfg.DisableSession = true
	//	}}
	Configure func(cfg *Config, c *app.ConfigContext)

	// Users looks the application's users up, by the id a credential
	// carries and by the login a person types:
	//
	//	&auth.Provider{Users: ormauth.Users[models.User]()}
	//
	// See Users for the contract. Without it (and without the deprecated
	// Opts.UserLoader) nothing authenticates.
	Users Users

	// RememberTokens keeps remember-me tokens. Nil keeps them in the
	// remember_tokens table on the application's SQL connection, when there
	// is one (see RememberTokensTable); with neither, Remember(true) fails.
	RememberTokens RememberStore

	Opts *Opts
}

type Auth struct {
	sess           *session.Session
	users          Users
	jwtSecret      []byte
	jwtClaims      jwt.MapClaims
	homeRoute      string
	loginRoute     string
	cookiePath     string
	cookieDomain   string
	cookieSecure   bool
	cookieHTTPOnly bool
	cookieSameSite http.SameSite
	jwtExpiration  time.Duration

	remember         RememberStore
	rememberLifetime time.Duration

	// Social sign-in. Empty unless Opts named a store and some providers,
	// which is what keeps a project that does not want it from paying for
	// anything beyond three nil fields.
	socialProviders map[string]SocialProvider
	socialStore     SocialStore
	linkPolicy      LinkPolicy
	appURL          string
}

type LoginResult struct {
	Err      error
	JwtToken string
	Cookie   *http.Cookie
}

// ErrNoAuthMechanism reports that neither a session nor a JWT secret is
// configured, so no request can be authenticated.
var ErrNoAuthMechanism = errors.New("auth: no authentication mechanism configured")

func New() *Auth {
	return &Auth{}
}

func (ap *Provider) Provide(a *app.ProviderContext) error {
	slog.Debug("Registering Auth")

	// An unconfigured &auth.Provider{} is valid and takes the defaults:
	// sessions on, no JWT.
	if ap.Opts == nil {
		ap.Opts = &Opts{}
	}
	cfg, err := app.RequireConfig[Config](a, "auth")
	if err != nil {
		return err
	}

	var sess *session.Session
	if !cfg.DisableSession {
		var err error
		sess, err = a.Services().Require[*session.Session]()
		if err != nil {
			return fmt.Errorf("auth: add the session provider to the providers, or set DisableSession: %w", err)
		}
	}
	jwtSecret := cfg.JwtSecret

	// Warn rather than refuse. Failing here would be circular: `lemmego run
	// appkey` boots this same provider stack to generate APP_KEY, which is
	// where the JWT secret usually comes from, so a hard error leaves a fresh
	// project unable to generate the key that would fix it. Check still fails
	// closed, so no request is authenticated in this state.
	if sess == nil && jwtSecret == "" {
		slog.Warn("auth: sessions are disabled and no JWT secret is set, so no request can be authenticated; " +
			"set JWT_SECRET or APP_KEY, or leave sessions enabled")
	}

	// A credential carries an id, so something has to turn that id back
	// into a user. Without Users nothing authenticates.
	//
	// Warned rather than refused for the same circularity as above: a hard
	// error here would break `lemmego run appkey` on a project whose Users
	// needs a database it has not configured yet. An application already in
	// production, though, has a dead protected area, so say so louder there.
	users := ap.Users
	if users == nil && ap.Opts.UserLoader != nil {
		users = LoaderUsers(ap.Opts.UserLoader)
	}
	if users == nil {
		message := "auth: no Users is configured, so no request can be authenticated; " +
			"set auth.Provider{Users: …}, such as ormauth.Users[models.User]()"
		if a.InProduction() {
			slog.Error(message)
		} else {
			slog.Warn(message)
		}
	}

	auth := &Auth{
		sess:           sess,
		users:          users,
		jwtSecret:      []byte(jwtSecret),
		homeRoute:      cfg.HomeRoute,
		loginRoute:     cfg.LoginRoute,
		cookiePath:     "/",
		cookieDomain:   "",
		cookieSecure:   a.InProduction(),
		cookieHTTPOnly: true,
		cookieSameSite: http.SameSiteLaxMode,
		jwtExpiration:  cfg.JwtExpiration,
		jwtClaims:      ap.Opts.JwtClaims,
	}
	if auth.homeRoute == "" {
		auth.homeRoute = "/home"
	}

	// Remember-me tokens live where the provider was told, or on the
	// application's connection; with neither, Remember(true) fails and
	// nothing else changes.
	auth.rememberLifetime = cfg.RememberLifetime
	auth.remember = ap.RememberTokens
	if auth.remember == nil {
		if conn, ok := db.Resolve(a); ok && conn != nil && conn.SQLDB() != nil {
			auth.remember = NewSQLRememberStore(conn)
		}
	}

	// The JWT cookie is issued beside the session cookie and takes its
	// settings from the same *session.Config, so the two agree about path,
	// domain, Secure, HttpOnly and SameSite. Without a session provider the
	// defaults above stand.
	if sc, ok := app.Lookup[*session.Config](a); ok && sc != nil {
		auth.cookiePath = sc.Cookie.Path
		auth.cookieDomain = sc.Cookie.Domain
		auth.cookieSecure = sc.Cookie.Secure
		auth.cookieHTTPOnly = sc.Cookie.HTTPOnly
		if sc.Cookie.SameSite != 0 {
			auth.cookieSameSite = sc.Cookie.SameSite
		}
	}

	if err := auth.wireSocial(a, ap.Opts, cfg.AppURL); err != nil {
		return err
	}

	if err := a.Register(auth); err != nil {
		return err
	}
	return nil
}

// wireSocial installs the social drivers, refusing a half-configured set.
//
// Refused rather than defaulted, because every half of this is load-bearing:
// a provider with no store cannot resolve anybody, and an AppURL the
// application did not state would have to be guessed from a request's Host —
// which a proxy rewrites, so every sign-in would break in production and
// work locally.
func (a *Auth) wireSocial(app_ app.App, opts *Opts, appURL string) error {
	if len(opts.SocialProviders) == 0 {
		return nil
	}
	if opts.SocialStore == nil {
		return fmt.Errorf("auth: %d social providers are configured but no "+
			"SocialStore, so nothing could resolve who is signing in",
			len(opts.SocialProviders))
	}
	if appURL == "" {
		return errors.New("auth: social providers need AppURL, because a " +
			"provider's redirect URI must match what was registered with it " +
			"exactly and cannot be derived from a request a proxy may have " +
			"rewritten")
	}

	a.socialProviders = make(map[string]SocialProvider, len(opts.SocialProviders))
	for _, provider := range opts.SocialProviders {
		if provider == nil {
			return errors.New("auth: a nil social provider was configured")
		}
		name := provider.Name()
		if name == "" {
			return fmt.Errorf("auth: social provider %T has no name", provider)
		}
		if existing, taken := a.socialProviders[name]; taken {
			return fmt.Errorf("auth: two social providers claim the name %q: "+
				"%T and %T", name, existing, provider)
		}
		a.socialProviders[name] = provider
	}
	store := opts.SocialStore(app_)
	if store == nil {
		return errors.New("auth: SocialStore returned nothing, so nothing " +
			"could resolve who is signing in")
	}
	a.socialStore = store
	a.linkPolicy = opts.LinkPolicy
	a.appURL = appURL
	return nil
}

func Guest(c app.Context) error {
	return Get(c.App()).Guest(c)
}

func Protected(c app.Context) error {
	return Get(c.App()).Protected(c)
}

// OptionalAuth checks for an authenticated user without blocking the request.
// If a valid session or JWT token is found, the user is silently populated in
// the context. Unlike Protected/Guest this never blocks — it always allows the
// request to proceed. Useful for public routes that optionally show user info.
func OptionalAuth(c app.Context) error {
	_ = Get(c.App()).Check(c)
	return c.Next()
}

// Login verifies password against a user the caller fetched.
//
// Deprecated: use Attempt, which looks the user up through Provider.Users.
// Removed in v0.9.0.
func Login(c app.Context, provider UserProvider, username, password string) *LoginResult {
	return Get(c.App()).Login(c, provider, username, password)
}

// LoginAs establishes a session and token for a user whose identity was
// verified some other way — a social callback, a magic link, an SSO
// assertion, an impersonation. See Auth.LoginAs.
func LoginAs(c app.Context, user any, opts ...Option) *LoginResult {
	return Get(c.App()).LoginAs(c, user, opts...)
}

func Check(c app.Context) error {
	return Get(c.App()).Check(c)
}

func (p *Provider) WithConfig(config *Opts) *Provider {
	p.Opts = config
	return p
}

func (a *Auth) Guest(c app.Context) error {
	if err := a.Check(c); err == nil {
		// Redirect to home
		return c.Redirect(a.homeRoute)
	}
	return c.Next()
}

func (a *Auth) Protected(c app.Context) error {
	if err := a.Check(c); err != nil {
		// A store that could not answer is a server fault, not a rejected
		// credential. Flattening it into 401 would log everyone out over a
		// blip and then stampede the login page when they all retry.
		var storeDown *UserStoreUnavailableError
		if errors.As(err, &storeDown) {
			return err
		}
		// A misconfiguration is also not a rejected credential. 401 would
		// send an operator hunting for a bad password.
		if errors.Is(err, ErrNoUserLoader) || errors.Is(err, ErrNoAuthMechanism) {
			return c.InternalServerError(err)
		}
		if a.redirectsToLogin(c) {
			return a.redirectToLogin(c)
		}
		return c.Unauthorized(fmt.Errorf("unauthorized: %w", err))
	}
	return c.Next()
}

// Check resolves the request's identity.
//
// Both mechanisms converge on an identifier, and the identifier is turned into
// a user by the application's Users. That convergence is the point: a handler
// sees the same concrete type whether the request arrived with a session
// cookie or a bearer token, because both ended in the same call.
func (a *Auth) Check(c app.Context) error {
	// Refuse when there is no mechanism to authenticate against. Returning nil
	// here would mean "authenticated", so Protected would admit anyone and
	// Guest would turn everyone away: an app configured with DisableSession
	// and no JWT secret would have a wide open protected area and an
	// unreachable login page.
	if a.sess == nil && len(a.jwtSecret) == 0 {
		return ErrNoAuthMechanism
	}

	// A user another middleware has already established is authenticated.
	// This is what lets an external token verifier — an OAuth2 guard, a
	// signed-header gateway, a test harness — run ahead of Protected without
	// auth needing to know anything about it, and without the dependency
	// pointing back the other way.
	//
	// It is also the per-request memo: ByID runs once even when
	// Protected, a group guard and a handler all ask.
	if existing := c.Get(UserKey); existing != nil {
		return nil
	}
	// An identity with no user behind it — a client-credentials token.
	if marked, _ := c.Get(authenticatedKey).(bool); marked {
		return nil
	}
	// A failure is memoised too. Without this, three middlewares against a
	// database with a thirty-second timeout is ninety seconds of a held
	// connection on one dying request.
	if failed, ok := c.Get(loadErrorKey).(error); ok && failed != nil {
		return failed
	}

	id, ok := c.Get(UserIDKey).(string)
	if !ok || id == "" {
		resolved, err := a.subjectFromRequest(c)
		if err != nil {
			// No session and no token: a remember-me cookie may still sign
			// the request in, starting a session for the rest of the visit.
			account, remembered, fresh, rememberErr := a.fromRemember(c)
			if rememberErr != nil {
				c.Set(loadErrorKey, rememberErr)
				return rememberErr
			}
			if !remembered {
				return err
			}
			if res := a.establish(c, account); res.Err != nil {
				return res.Err
			}
			if !fresh {
				return nil
			}
			if err := dispatch(c, LoggedIn{ID: account.ID, User: account.User, Remembered: true}); err != nil {
				return err
			}
			return nil
		}
		id = resolved
		// Set before loading, so anything that only needs an id — a consent
		// screen, an audit line — works even when the load fails.
		c.Set(UserIDKey, id)
	}

	// Through the request's memo as well as c.Set: a Context built earlier
	// from the same request — i18n's late locale hook builds one to read the
	// reader's language — loads the user on a context nobody else sees, and
	// without the memo the route's own Protected loaded it a second time.
	user, err := app.Memo(c, "auth:user:"+id, func() (any, error) { return a.loadUser(c, id) })
	if err != nil {
		c.Set(loadErrorKey, err)
		return err
	}
	c.Set(UserKey, user)
	return nil
}

// subjectFromRequest takes an identifier from whichever credential the request
// carries.
//
// Each configured mechanism gets a turn, and only the failure of all of them
// is a failure. Sequential checks that all had to succeed would make the
// later mechanisms unreachable whenever an earlier one is enabled, and would
// reject a request that carried a session for not also carrying a token.
func (a *Auth) subjectFromRequest(c app.Context) (string, error) {
	var failures []error

	if a.sess != nil {
		if id, ok := a.sess.GetAs[string](c.RequestContext(), UserIDKey); ok && id != "" {
			return id, nil
		}
		failures = append(failures, errors.New("no user in session"))
	}

	if len(a.jwtSecret) > 0 {
		token, err := a.tokenFromRequest(c)
		if err != nil {
			failures = append(failures, err)
		} else if subject, err := a.jwtSubject(token); err != nil {
			failures = append(failures, err)
		} else {
			return subject, nil
		}
	}

	return "", errors.Join(failures...)
}

// loadUser asks the application's Users for id and normalises the answer.
func (a *Auth) loadUser(c app.Context, id string) (any, error) {
	if a.users == nil {
		return nil, ErrNoUserLoader
	}

	account, err := a.users.ByID(c, id)
	user := account.User

	switch {
	case errors.Is(err, ErrUserNotFound):
		return nil, a.revoke(c, err)

	case err != nil:
		// A cancelled request is the client hanging up, not the store
		// failing. Reporting it as an outage buries the real ones.
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("auth: loading the authenticated user: %w", err)
		}
		slog.Error("auth: the user store could not answer", "error", err, "user_id", id)
		return nil, unavailable(err)

	case isNilUser(user):
		// A loader that reports "no rows" as (nil, nil), or hands back a typed
		// nil pointer, must not authenticate anyone: a (*models.User)(nil) is
		// not nil as an any, so it would satisfy both the short-circuit above
		// and UserAs's assertion, and the first handler to read a field would
		// dereference nil.
		return nil, a.revoke(c, ErrUserNotFound)
	}

	return user, nil
}

// revoke destroys the credential behind an identity that no longer exists, so
// the next request is anonymous rather than another futile lookup of a dead id
// on every request until the session or token expires.
func (a *Auth) revoke(c app.Context, cause error) error {
	a.clearSession(c.RequestContext())
	a.forgetRemember(c)
	c.SetCookie(&http.Cookie{
		Name:     "jwt",
		Value:    "",
		Path:     a.cookiePath,
		Domain:   a.cookieDomain,
		Secure:   a.cookieSecure,
		HttpOnly: a.cookieHTTPOnly,
		SameSite: a.cookieSameSite,
		MaxAge:   -1,
	})
	return cause
}

// tokenFromRequest reads the JWT from the jwt cookie, falling back to the
// Authorization header.
//
// The header is parsed as a scheme and a token rather than by trimming a
// literal prefix: the old form missed the capitalised "Bearer " that every
// standards-compliant client sends, and removed the substring wherever else
// it appeared.
func (a *Auth) tokenFromRequest(c app.Context) (string, error) {
	if cookie, err := c.Request().Cookie("jwt"); err == nil && cookie.Value != "" {
		return cookie.Value, nil
	}

	header := strings.TrimSpace(c.Header("Authorization"))
	if header == "" {
		return "", errors.New("no jwt cookie and no Authorization header")
	}
	scheme, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "bearer") {
		return "", errors.New("Authorization header is not a Bearer token")
	}
	if token = strings.TrimSpace(token); token == "" {
		return "", errors.New("Bearer token is empty")
	}
	return token, nil
}

// jwtSubject verifies the token and returns its sub claim.
//
// The token carries nothing else about the user. It is signed, not encrypted,
// so anything embedded in it is readable by whoever holds it — which, before
// this, meant every field of the user row that was not tagged json:"-", and
// a stale copy of them at that.
func (a *Auth) jwtSubject(rawToken string) (string, error) {
	token, err := jwt.Parse(rawToken,
		func(*jwt.Token) (any, error) { return a.jwtSecret, nil },
		// Pin the algorithm through the library rather than checking inside
		// the key function: this rejects alg:none before the key is reached
		// at all.
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
	)
	if err != nil {
		return "", err
	}
	if !token.Valid {
		return "", errors.New("invalid jwt")
	}

	subject, err := token.Claims.GetSubject()
	if err != nil || subject == "" {
		return "", errors.New("jwt has no sub claim")
	}
	return subject, nil
}

// Login verifies a password against a user the caller already fetched, and
// establishes the session and token.
//
// userProvider may be nil — or a typed nil — when no account has the
// username: Login then fails with ErrUsernameMismatch after spending the same
// bcrypt comparison a real account costs.
//
// Deprecated: Attempt looks the user up itself, through Provider.Users, and
// answers every failure alike:
//
//	if err := auth.Attempt(c, in.Email, in.Password); err != nil { return err }
//
// Login is removed in v0.9.0.
func (a *Auth) Login(c app.Context, userProvider UserProvider, username, password string) *LoginResult {
	if isNilProvider(userProvider) || userProvider.GetUsername() != username {
		spendAComparison(password)
		return &LoginResult{Err: ErrUsernameMismatch}
	}

	if err := compareHashAndPassword([]byte(userProvider.GetPassword()), []byte(password)); err != nil {
		return &LoginResult{Err: ErrPasswordMismatch}
	}

	return a.LoginAs(c, userProvider)
}

// LoginAs signs in a user whose identity was established some other way —
// a social callback, a magic link, an SSO assertion, a registration that
// just created the account, an administrator impersonating a user — without
// comparing a password.
//
// user is an Account, the application's own user value when Users can tell
// its id (ormauth's can: see Identifier), or a legacy UserProvider. It does
// everything Attempt does after the password check: renews the session id
// against fixation, writes the id into the session, mints the JWT and sets
// its cookie, issues a remember-me token with Remember(true), and dispatches
// LoggedIn. The result carries the JWT and any error.
//
// The caller is responsible for having verified the identity. LoginAs will
// authenticate whoever it is handed, which is exactly why it is named for what
// it does.
func (a *Auth) LoginAs(c app.Context, user any, opts ...Option) *LoginResult {
	account, err := a.accountOf(c, user)
	if err != nil {
		return &LoginResult{Err: err}
	}
	token, err := a.signIn(c, account, options(opts))
	return &LoginResult{Err: err, JwtToken: token}
}

// accountOf turns what LoginAs was handed into an Account.
func (a *Auth) accountOf(c app.Context, user any) (Account, error) {
	switch u := user.(type) {
	case Account:
		if isNilUser(u.User) {
			return Account{}, ErrUserNotFound
		}
		if u.ID == "" {
			return Account{}, ErrMissingUserID
		}
		return u, nil
	case *Account:
		if u == nil {
			return Account{}, ErrUserNotFound
		}
		return a.accountOf(c, *u)
	}
	if isNilUser(user) {
		return Account{}, ErrUserNotFound
	}
	if p, ok := user.(UserProvider); ok {
		id := p.GetID()
		if id == "" {
			return Account{}, ErrMissingUserID
		}
		return Account{ID: id, PasswordHash: p.GetPassword(), User: user}, nil
	}
	if ider, ok := a.users.(Identifier); ok {
		if id, ok := ider.IDOf(user); ok && id != "" {
			// The hash, which a remember-me token is tied to, is the
			// store's to report.
			account, err := a.users.ByID(c, id)
			if err != nil {
				return Account{}, err
			}
			account.User = user
			if account.ID == "" {
				account.ID = id
			}
			return account, nil
		}
		return Account{}, ErrMissingUserID
	}
	return Account{}, fmt.Errorf("auth: LoginAs cannot tell the id of a %T: pass an auth.Account, or configure a Users that implements auth.Identifier (ormauth does)", user)
}

// establish writes a verified identity into the request: it renews the
// session id against fixation, puts the id in the session, mints the JWT and
// sets its cookie, and seeds the request with the user.
func (a *Auth) establish(c app.Context, account Account) *LoginResult {
	loginResult := &LoginResult{}

	// sub is the identity now, not decoration: it is the id Users.ByID is
	// handed on every subsequent request. An empty one would mint a
	// credential whose very next request fails, so fail the login instead of
	// succeeding into a broken session.
	id := account.ID
	if id == "" {
		loginResult.Err = ErrMissingUserID
		return loginResult
	}

	if string(a.jwtSecret) != "" {
		claims := make(jwt.MapClaims, len(a.jwtClaims)+3)
		for key, value := range a.jwtClaims {
			claims[key] = value
		}

		// sub, iat and exp are applied last and unconditionally, so a
		// configured Opts.JwtClaims{"sub": …} cannot override the real
		// subject — which would be privilege escalation now that sub is
		// what Users.ByID looks up.
		if _, taken := claims["sub"]; taken {
			slog.Warn("auth: Opts.JwtClaims sets sub, which identifies the user; it is being ignored")
		}
		now := time.Now()
		if c != nil {
			now = c.Now()
		}
		claims["sub"] = id
		claims["iat"] = now.Unix()
		claims["exp"] = now.Add(a.jwtExpirationOrDefault()).Unix()
		token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)

		tokenString, err := token.SignedString(a.jwtSecret)
		if err != nil {
			loginResult.Err = fmt.Errorf(ErrJwtCouldNotBeSigned.Error()+": %w", err)
			return loginResult
		}

		loginResult.JwtToken = tokenString
	}

	if a.sess != nil && c != nil {
		// Rotate the session id before the identity is written into it.
		// Without this an attacker who can plant a session cookie in the
		// victim's browser before they log in still holds a valid id
		// afterwards, and is authenticated as them — session fixation.
		// RenewToken issues a new id and carries the existing data across,
		// so the CSRF token in the session survives and the next request is
		// not rejected as expired.
		//
		// A failure here fails the login: completing it would leave the user
		// authenticated under the id the attacker chose.
		if err := a.renewSession(c.RequestContext()); err != nil {
			loginResult.Err = err
			return loginResult
		}
		// An identifier, not the object: gob would write every exported
		// field into the session store, the password hash included.
		a.sess.Put(c.RequestContext(), UserIDKey, id)
	}

	// Seed the request memo, so the response handler renders the user it just
	// verified instead of reading the row straight back.
	if c != nil {
		c.Set(UserIDKey, id)
		c.Set(UserKey, account.User)
		c.Set(loadErrorKey, nil)
	}

	if loginResult.JwtToken != "" && c != nil {
		c.Set(tokenKey, loginResult.JwtToken)
		c.SetCookie(a.cookie("jwt", loginResult.JwtToken, 0))
	}

	return loginResult
}

// renewSession rotates the session id, keeping the data in it. It is the
// session-fixation defence: an attacker who plants a session cookie in the
// victim's browser before they log in must not still hold a valid id after.
func (a *Auth) renewSession(ctx context.Context) error {
	if a.sess == nil {
		return nil
	}
	if err := a.sess.RenewToken(ctx); err != nil {
		return fmt.Errorf("renewing the session on login: %w", err)
	}
	return nil
}

// clearSession destroys the session behind a logout, so the id it was
// authenticated under stops being valid and nothing outlives the logged-in
// user. Anything written afterwards lands in a fresh session.
func (a *Auth) clearSession(ctx context.Context) {
	if a.sess == nil {
		return
	}
	err := a.sess.Destroy(ctx)
	if err == nil {
		return
	}

	// The store refused to delete the record, so the data is still there and
	// the user would stay logged in. Remove the identity and rotate the id
	// explicitly rather than report a logout that did not happen.
	slog.Error("auth: could not destroy the session on logout", "error", err)
	a.sess.Pop(ctx, UserIDKey)
	if err := a.sess.RenewToken(ctx); err != nil {
		slog.Error("auth: could not rotate the session id on logout", "error", err)
	}
}

func (a *Auth) jwtExpirationOrDefault() time.Duration {
	if a.jwtExpiration > 0 {
		return a.jwtExpiration
	}
	return 24 * time.Hour
}

// Logout signs the request's user out: it destroys the session, removes the
// JWT cookie, deletes the remember-me token the request carries and expires
// its cookie, and dispatches LoggedOut.
//
// The whole session is destroyed rather than just the user key, so the id the
// session was authenticated under stops being valid and no other data outlives
// the logged-in user. Anything written afterwards — a flash message on the way
// to the login page, say — lands in a fresh session. Other browsers the user
// was remembered in stay signed in; Forget signs them out too.
func (a *Auth) Logout(c app.Context) {
	id, _ := UserID(c)
	if id == "" && a.sess != nil {
		id, _ = a.sess.GetAs[string](c.RequestContext(), UserIDKey)
	}
	a.forgetRemember(c)
	a.clearSession(c.RequestContext())
	c.SetCookie(a.cookie("jwt", "", -1))
	c.Set(UserKey, nil)
	c.Set(UserIDKey, "")
	if err := dispatch(c, LoggedOut{ID: id}); err != nil {
		slog.Error("auth: a LoggedOut listener failed", "error", err)
	}
}

// Logout clears the user's session and removes the JWT cookie.
func Logout(c app.Context) {
	Get(c.App()).Logout(c)
}

func Get(a app.App) *Auth {
	return app.Get[*Auth](a)
}

// Provides declares the authenticator this provider registers.
func (p *Provider) Provides() []app.Key {
	return []app.Key{app.KeyOf[*Auth]()}
}

// Needs orders auth after the session provider, whose store keeps the
// signed-in user, and after a database connector, whose connection keeps
// remember-me tokens. Both optional: DisableSession needs no session, and
// without a connection remember-me is off.
func (p *Provider) Needs() []app.Key {
	return []app.Key{app.KeyOf[*session.Session]().Optional(), app.KeyOf[db.Connection]().Optional()}
}
