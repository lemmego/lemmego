// Package provider wires lemmego/i18n into an application.
//
// It is a subpackage rather than the module root because it imports app,
// which reaches db and therefore a SQL driver. A worker rendering a mail
// subject imports the root and pays for none of that — see i18n/deps_test.go,
// which fails if the split stops being real.
package provider

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lemmego.org/app"
	"lemmego.org/i18n"
)

var (
	_ app.Provider            = (*Provider)(nil)
	_ app.PublishableProvider = (*Provider)(nil)
)

// DefaultPath is where an application's catalogue lives.
//
// Under resources/ rather than in a lang/ directory at the project root, and
// that is not a style choice. A Dockerfile copies resources/ wholesale
// already — the one in the application this was built against carries a
// comment saying so, added after resources/mail was left out once and the
// image served no email templates. A new top-level directory read at runtime
// would be the same mistake a second time: the image boots, serves the
// default language, and can serve nothing else.
const DefaultPath = "resources/lang"

// DefaultCookie is the cookie a reader's chosen locale is remembered in.
const DefaultCookie = "locale"

// DefaultCountryHeader is where Cloudflare puts the visitor's country.
const DefaultCountryHeader = "CF-IPCountry"

// Provider registers a translator and resolves each request's locale.
//
// Which locales it speaks and how a request's locale is chosen is
// *provider.Config, read from I18N_*; the fields here are what only code can
// say.
type Provider struct {
	// Configure changes the configuration after it is read from I18N_* and
	// before it is validated:
	//
	//	&i18nprovider.Provider{Configure: func(cfg *i18nprovider.Config, c *app.ConfigContext) {
	//	    cfg.QueryKey = "lang"
	//	}}
	Configure func(cfg *Config, c *app.ConfigContext)

	// FS is a catalogue to read instead of the filesystem, for a deployment
	// that ships one binary and no resources directory:
	//
	//	//go:embed resources/lang
	//	var langFS embed.FS
	//
	//	&provider.Provider{FS: langFS, Root: "resources/lang"}
	//
	// Set it for production. The filesystem is the convenient default for
	// development, where a translator edits a file and reloads.
	FS   fs.FS
	Root string

	// Catalog, if set, is used as-is and nothing is loaded. For a test, or an
	// application that assembles its own.
	Catalog *i18n.Catalog

	// Mount is the catalogues modules ship, keyed by namespace:
	//
	//	Mount: map[string]fs.FS{"authz": authz.Catalogue()}
	//
	// which makes authz::errors.forbidden resolvable, and lets an
	// application override one message by publishing
	// resources/lang/vendor/authz/<locale>/errors.json and editing it.
	//
	// Mounted after the application's own files are read and before
	// anything can translate, which is the only window there is: the
	// vendor/ overrides have to already be loaded for a module's message
	// to lose to an application's, and a request must not be able to
	// observe a half-mounted catalogue.
	Mount map[string]fs.FS

	// UserLocale returns a signed-in reader's stored preference.
	//
	// Called lazily, on the request's first translation — not from the
	// middleware. The middleware wraps the mux, so it runs before the route's
	// own authentication handler and there is no reader to ask yet. This is
	// the same trap an eager shared prop fell into once, where signed-in
	// people got the signed-out sidebar; here it would be the wrong language.
	UserLocale func(c app.Context) (string, bool)

	// CountryLocales maps a country code, as a geolocating proxy reports it,
	// to the locale a visitor from there gets: {"DE": "de", "BR": "pt-BR"}.
	// It is consulted after a chosen locale (query parameter, cookie, stored
	// preference) and before Accept-Language, so a visitor who never picked
	// a language sees the country's rather than their browser's. A country
	// not in the map, or a mapped locale that is not supported, falls
	// through to Accept-Language. Nil turns the step off. The header is
	// Config.CountryHeader.
	CountryLocales map[string]string

	cfg      *Config
	catalog  *i18n.Catalog
	app      app.App
	fallback *i18n.Translator // the catalogue's default-locale translator
}

// LoadConfig resolves the application's *provider.Config in the configure
// phase.
func (p *Provider) LoadConfig(c *app.ConfigContext) {
	p.cfg = app.ResolveConfig(c, "i18n", ConfigFromEnv, p.Configure)
	p.cfg.Path = c.App().Path(p.cfg.Path)
}

// config is the resolved configuration, or the defaults for a provider used
// without an application — to Load a catalogue or drive Negotiate from a
// test.
func (p *Provider) config() *Config {
	if p.cfg != nil {
		return p.cfg
	}
	defaults := DefaultConfig()
	return &defaults
}

func (p *Provider) Provide(a *app.ProviderContext) error {
	cfg, err := app.RequireConfig[Config](a, "i18n")
	if err != nil {
		return err
	}
	p.cfg = cfg
	catalog, err := p.Load()
	if err != nil {
		return err
	}
	p.catalog = catalog
	// Kept so the late hook can build a context the application's own code
	// can use: UserLocale almost certainly reads a repository out of the
	// container, and a context with no application would hand it nil.
	p.app = a

	// Registered under the interface, not the concrete type: app's own
	// documentation records that Service keys on the dynamic type, so an
	// interface-typed service has to go in and come out through
	// Lookup/Get.
	if _, err := a.RegisterIfAbsent[app.Localizer](localizer{catalog.In(catalog.Default())}); err != nil {
		return err
	}
	// So a language picker can reach Remember from a handler; see the
	// package-level Remember.
	if err := a.Register(p); err != nil {
		return err
	}

	// The process-wide default, so a worker, a CLI command or a code path
	// nobody thought about gets sentences rather than keys.
	//
	// An application that shares its process (apptest) only fills an empty
	// slot: its own contexts find its translator through the resolver this
	// package's init installs. See app.WithSharedProcess.
	p.fallback = catalog.In(catalog.Default())
	if !app.SharesProcess(a) {
		i18n.SetDefault(p.fallback)
	} else {
		i18n.SwapDefault(nil, p.fallback)
	}

	// Installed here rather than returned from AddMiddlewares, because
	// AddMiddlewares goes to the router's per-route chain, which does not run
	// for Handle/HandleFunc routes or for the 404 catch-all. A 404 page in
	// the wrong language is exactly the kind of thing nobody notices for a
	// year.
	a.Router().Use(p.Negotiate())
	return nil
}

// Load builds the catalogue this provider would register.
//
// Exported so an application can assemble the catalogue without booting — to
// mount a module's messages before Provide runs, or to assert in a test that
// the files on disk parse and resolve. Provide calls it exactly once.
func (p *Provider) Load() (*i18n.Catalog, error) {
	if p.Catalog != nil {
		return p.mount(p.Catalog, nil)
	}

	cfg := p.config()
	supported := cfg.Supported
	if len(supported) == 0 {
		supported = []string{"en"}
	}

	if p.FS != nil {
		root := p.Root
		if root == "" {
			root = "."
		}
		return p.mount(i18n.LoadFS(p.FS, root, supported...))
	}

	path := cfg.Path
	if path == "" {
		path = DefaultPath
	}
	return p.mount(i18n.LoadDir(locate(path), supported...))
}

// Catalogue returns the loaded catalogue, for an application that wants to
// mount a module's messages or inspect the misses.
//
// Before Provide has run it answers with whatever Catalog was set, which is
// what makes Negotiate drivable from a test without booting an application.
func (p *Provider) Catalogue() *i18n.Catalog {
	if p.catalog != nil {
		return p.catalog
	}
	return p.Catalog
}

// Negotiate returns the middleware that settles each request's locale.
func (p *Provider) Negotiate() app.HTTPMiddleware {
	cfg := p.config()
	cookieName := cfg.CookieName
	if cookieName == "" {
		cookieName = DefaultCookie
	}
	queryKey, countryHeader := cfg.QueryKey, cfg.CountryHeader

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			catalog := p.Catalogue()
			neg := catalog.Negotiator()
			resolved, source := p.resolve(r, neg, cookieName, queryKey, countryHeader)

			// Remembered now, while the locale is known and before the
			// handler writes anything.
			//
			// Only for the query parameter, and that is the one case that
			// needs it: validation errors are rendered in the locale of the
			// failing POST and read back after a redirect, so without
			// persisting it a reader who arrived on ?lang=fr would see French
			// everywhere except their own error messages. A cookie or a
			// header needs no help. Doing it here also means no
			// ResponseWriter wrapper — and a wrapper that forgot to forward
			// http.Flusher would turn every event stream into a response that
			// delivers nothing, which this framework has shipped once already.
			if source == i18n.SourceQuery && cookieName != "-" {
				http.SetCookie(w, &http.Cookie{
					Name:     cookieName,
					Value:    resolved.Locale,
					Path:     "/",
					HttpOnly: true, // nothing on the client reads it; the locale arrives as data
					Secure:   r.TLS != nil,
					SameSite: http.SameSiteLaxMode,
					Expires:  time.Now().AddDate(1, 0, 0),
				})
			}

			resolved.Source = source
			translator := catalog.Deferred(resolved, p.lateLocale(w, r, catalog.In(resolved.Locale)))

			// On both keys, and that is not belt-and-braces.
			//
			// api's key is what ctx.T() reads, so the validator and the HTTP
			// sentinels find it. i18n's own key is what i18n.LocaleOf reads,
			// and that is the one mail accepts — func(context.Context)
			// string, so mail never imports this module. Without it, a
			// verification email sent from inside a French request would
			// render in English, because the only thing that knew the locale
			// was a key mail cannot see.
			ctx := app.ContextWithTranslator(r.Context(), translator)
			ctx = i18n.With(ctx, translator)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// resolve runs the cheap sources, in order of precedence.
func (p *Provider) resolve(r *http.Request, neg *i18n.Negotiator, cookieName, queryKey, countryHeader string) (i18n.Resolution, i18n.Source) {
	if queryKey != "" {
		if value := r.URL.Query().Get(queryKey); value != "" {
			if res, ok := neg.Lookup(value); ok {
				return res, i18n.SourceQuery
			}
		}
	}
	if cookieName != "-" {
		if cookie, err := r.Cookie(cookieName); err == nil && cookie.Value != "" {
			if res, ok := neg.Lookup(cookie.Value); ok {
				return res, i18n.SourceCookie
			}
		}
	}
	if res, ok := p.fromCountry(r, neg, countryHeader); ok {
		return res, i18n.SourceCountry
	}
	if res, ok := neg.FromHeader(r.Header.Get("Accept-Language")); ok {
		return res, i18n.SourceHeader
	}
	return neg.Default(), i18n.SourceDefault
}

// fromCountry maps the country header through CountryLocales.
func (p *Provider) fromCountry(r *http.Request, neg *i18n.Negotiator, header string) (i18n.Resolution, bool) {
	if len(p.CountryLocales) == 0 {
		return i18n.Resolution{}, false
	}
	if header == "" {
		header = DefaultCountryHeader
	}
	country := strings.ToUpper(strings.TrimSpace(r.Header.Get(header)))
	if country == "" {
		return i18n.Resolution{}, false
	}
	locale, ok := p.CountryLocales[country]
	if !ok {
		return i18n.Resolution{}, false
	}
	return neg.Lookup(locale)
}

// lateLocale adapts UserLocale into the hook the translator calls on first
// use.
//
// UserLocale is handed a Context for the request as it stands when the hook
// runs — the router's, with what the route's middleware set (a tenant, the
// user Protected loaded) and the response writer that answers the request —
// because it is application code that may sign the reader in. auth.Check
// with a remember-me cookie replaces the token and sends the new one in a
// cookie; on a Context with no writer the token was replaced and its cookie
// lost, so the next request found neither and signed the reader out.
//
// A Context of its own rather than the router's itself, for one reason: its
// translator. The hook runs while the request's translator settles its
// locale, so a translation from inside it — a listener of the sign-in that
// mails the reader — would wait on itself. Its translator is the one the
// cheap sources settled (provisional), which is the locale the reader had
// before their stored preference was known. Before the router has built a
// Context, in an http.Handler middleware, the request and writer are the
// middleware's own.
func (p *Provider) lateLocale(w http.ResponseWriter, r *http.Request, provisional *i18n.Translator) func() (string, bool) {
	if p.UserLocale == nil {
		return nil
	}
	return func() (string, bool) {
		defer func() {
			// A stored preference usually means a database read, and a panic
			// there must cost one reader their language rather than the whole
			// request. The framework's own event emitter was criticised for
			// lacking exactly this.
			if problem := recover(); problem != nil {
				slog.Error("i18n: reading the reader's locale panicked", "panic", problem)
			}
		}()
		request, writer := r, w
		if routed, ok := app.ContextOf(r.Context()); ok {
			request, writer = routed.Request(), routed.ResponseWriter()
		}
		ctx := app.ContextWithTranslator(request.Context(), provisional)
		ctx = i18n.With(ctx, provisional)
		return p.UserLocale(app.NewContext(p.app, writer, request.WithContext(ctx)))
	}
}

// From returns the request's translator.
//
// Never nil: a request that somehow reached a handler without the middleware
// gets the process default, so a page renders in the default language rather
// than panicking.
func From(c app.Context) *i18n.Translator {
	if t, ok := app.TranslatorFromContext(c.RequestContext()).(*i18n.Translator); ok && t != nil {
		return t
	}
	return i18n.FromContext(c.RequestContext())
}

// Prefer overrides the request's locale from a handler.
//
// It returns i18n.ErrLocaleAlreadyUsed once anything on this request has been
// translated, rather than silently doing nothing — the caller would otherwise
// have no way to know the page it is about to render disagrees with the
// sentence it already rendered.
func Prefer(c app.Context, locale string) error {
	return From(c).Prefer(locale)
}

// Remember is Provider.Remember for the application's registered provider,
// for a language picker's handler, which has no provider of its own to call
// it on. An unsupported locale is refused with *i18n.UnsupportedLocaleError,
// and an application with no i18n provider gets an error rather than a
// cookie nothing reads.
func Remember(c app.Context, locale string) error {
	p, ok := c.App().Services().Lookup[*Provider]()
	if !ok || p == nil {
		return errors.New("i18n: no provider is registered")
	}
	return p.Remember(c, locale)
}

// Remember writes a reader's chosen locale to the cookie, for a language
// picker.
//
// The locale is checked against the supported list first, and stored in its
// canonical spelling. That this request has already been translated does not
// stop it: the choice is for the requests after this one, and a picker that
// silently remembered nothing because a shared prop translated a string first
// is the failure this ordering avoids.
func (p *Provider) Remember(c app.Context, locale string) error {
	catalog := p.Catalogue()
	if catalog == nil {
		return errors.New("i18n: the provider has no catalogue")
	}
	resolved, ok := catalog.Negotiator().Lookup(locale)
	if !ok {
		return &i18n.UnsupportedLocaleError{Locale: locale, Supported: catalog.Locales()}
	}
	locale = resolved.Locale
	if err := Prefer(c, locale); err != nil && !errors.Is(err, i18n.ErrLocaleAlreadyUsed) {
		return err
	}
	cookieName := p.config().CookieName
	if cookieName == "" {
		cookieName = DefaultCookie
	}
	if cookieName == "-" {
		return nil
	}
	r := c.Request()
	http.SetCookie(c.ResponseWriter(), &http.Cookie{
		Name:     cookieName,
		Value:    locale,
		Path:     "/",
		HttpOnly: true,
		Secure:   r != nil && r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Now().AddDate(1, 0, 0),
	})
	return nil
}

// localizer adapts *i18n.Translator to app.Localizer.
//
// The adapter exists for one reason: For returns a concrete
// *i18n.Translator and the interface wants an app.Translator, and Go demands
// the exact return type. Everything else is promoted from the embedded value.
type localizer struct{ *i18n.Translator }

func (l localizer) For(locale string) app.Translator { return l.Translator.For(locale) }

// AddPublishables offers the framework's own English for editing.
//
// It needs no new command: app/publish.go
// already has the --tags selector and already refuses to overwrite a file
// somebody has edited, so `lemmego run publish --tags=i18n` is the whole
// feature.
func (p *Provider) AddPublishables() []*app.Publishable {
	path := p.config().Path
	if path == "" {
		path = DefaultPath
	}

	var out []*app.Publishable
	builtin := i18n.Builtin()
	entries, err := fs.ReadDir(builtin, "en")
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := fs.ReadFile(builtin, "en/"+entry.Name())
		if err != nil {
			continue
		}
		out = append(out, &app.Publishable{
			FilePath: filepath.Join(path, "en", entry.Name()),
			Content:  data,
			Tag:      TagCatalog,
		})
	}
	return out
}

// TagCatalog selects this provider's publishables.
//
// Namespaced, because --tags is a hard selector that errors on an unknown
// tag, so two providers sharing a generic name like "config" would be
// indistinguishable.
const TagCatalog = "i18n"

// locate resolves a relative catalogue path by searching upward.
//
// This is config's findEnvFile, for the same reason and against the same
// failure. `go test ./internal/...` runs each package with the working
// directory set to that package, so a relative "resources/lang" does not
// exist from there — and because a missing catalogue directory is
// deliberately not an error, the result is not a failure anybody can see. The
// application boots, every key renders as itself, and the suite reports that
// as a page whose text has simply changed.
//
// An absolute path is returned untouched: a caller who wrote one meant it.
// So is a relative path that resolves from here, which is the normal case of
// a binary started at the project root. Only when neither holds does this
// walk up, and it stops at the first ancestor that has the directory, or at a
// go.mod — past the module there is nothing of this project to find, and
// walking to / would let one project read another's catalogue.
func locate(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if _, err := os.Stat(path); err == nil {
		return path
	}

	dir, err := os.Getwd()
	if err != nil {
		return path
	}
	for {
		candidate := filepath.Join(dir, path)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return path
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return path
		}
		dir = parent
	}
}

// mount folds the module catalogues in, so Load has one return path.
func (p *Provider) mount(cat *i18n.Catalog, err error) (*i18n.Catalog, error) {
	if err != nil {
		return nil, err
	}
	for namespace, fsys := range p.Mount {
		if err := cat.Mount(namespace, fsys, "."); err != nil {
			return nil, fmt.Errorf("i18n: mounting %q: %w", namespace, err)
		}
	}
	return cat, nil
}

// init teaches the i18n package how to find a context's application's
// default translator, which it cannot import app to do itself.
func init() {
	i18n.SetContextResolver(func(ctx context.Context) (*i18n.Translator, bool) {
		a, ok := app.FromContext(ctx)
		if !ok {
			return nil, false
		}
		p, ok := app.Lookup[*Provider](a)
		if !ok || p == nil {
			return nil, true
		}
		return p.fallback, true
	})
}

// Shutdown removes the process default translator if it is this provider's,
// so a later application in the process can install its own.
func (p *Provider) Shutdown(context.Context) error {
	if p.fallback != nil {
		i18n.SwapDefault(p.fallback, nil)
	}
	return nil
}
