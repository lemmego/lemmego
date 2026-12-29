---
title: Inertia.js
type: docs
prev: docs/frontend/templ
next: docs/frontend/vite
weight: 43
sidebar:
  open: true
---

If you want React or Vue in your pages, the usual price is building two
applications: a Go API that returns JSON, and a JavaScript app with its own
router, its own data fetching and its own idea of what URL you are on. You
then keep those two in agreement forever.

[Inertia](https://inertiajs.com/) removes that second application. You keep
routing and data loading in Go exactly as you have been, and your handler
finishes by naming a component and handing it some data:

```go
return inertia.Respond(c, "Posts/Show", app.M{"post": post})
```

Inertia renders `Posts/Show.tsx` with that data as its **props**. There is no
API to design, no client-side router to keep in sync, and no duplicated URL
list — your routes are still the ones in `internal/routes/`.

What you get in return is that clicking a link does not reload the page.
Inertia fetches the next page's props over the network and swaps the
component, so the browser never goes blank.

## Setup

The Inertia provider is registered in `bootstrap/providers.go`:

```go
import (
    "lemmego.org/inertia"
)

func LoadProviders() []app.Provider {
    return []app.Provider{
        &inertia.Provider{},
    }
}
```

The provider automatically configures default options: version from manifest
file, a flash provider over the session (in memory when the application has
none), and server-side rendering, which is on
unless you turn it off.

### Configuration

The provider reads its configuration, `inertia.Config`, from the environment
once, before anything starts:

| Env variable | Field | Default |
|---|---|---|
| `INERTIA_SSR` | `SSR` | `true` |
| `INERTIA_SSR_URL` | `SSRURL` | empty — see [Which renderer answers](#which-renderer-answers) |
| `INERTIA_SSR_PORT` | `SSRPort` | `13714` — the standalone renderer's port on this machine |
| `INERTIA_DEVTOOLS_ENABLED` | `DevTools` | on unless `APP_ENV` is `production` or `test` |
| — | `StrictSSR` | on outside production; see [When a render fails](#when-a-render-fails) |
| — | `RootTemplate` | `resources/views/root.html` |
| — | `AllowHotFile` | `false`; see [The hot file in production](#the-hot-file-in-production) |

A `Configure` hook decides in code. It runs after the environment is read and
after `Options`, so it has the last word over both:

```go
&inertia.Provider{
    Configure: func(cfg *inertia.Config, c *app.ConfigContext) {
        cfg.RootTemplate = "web/root.html"
    },
}
```

Read the resolved value with `app.Lookup[*inertia.Config](a)`.

### Options

| Option | Description |
|--------|-------------|
| `WithVersion(v string)` | Set a fixed asset version string |
| `WithVersionFromFile(path)` | Derive version from a file's checksum |
| `WithVersionFromFileFS(fs, path)` | Derive version from an embedded filesystem |
| `WithSSR()` | Enable SSR with auto-detected URL (Vite dev in dev, `127.0.0.1:13714` in prod) |
| `WithSSRAt(url)` | Enable SSR and send renders to this URL |
| `WithSSRURL(url)` | Send renders to this URL without turning SSR on |
| `WithSSRTimeout(d)` | How long one render may take before it gives up |
| `WithFlashProvider(p)` | Custom flash data provider |
| `WithContainerID(id)` | Root container element ID (default `"app"`) |
| `WithEncryptHistory()` | Enable history encryption |
| `WithJSONMarshaller(m)` | Custom JSON marshaller |
| `WithLogger(l)` | Custom logger |
| `WithSSRHTTPClient(c)` | Custom HTTP client for SSR. Its transport is wrapped, so renders still resolve the renderer per request |
| `WithVite(opts...)` | Full Vite integration with preloading |

## Rendering a Page

```go
import "lemmego.org/inertia"

func MyHandler(c app.Context) error {
    return inertia.Respond(c, "Users/Index", map[string]any{
        "users": users,
    })
}
```

The page component name corresponds to a file in `resources/js/Pages/`:

```
resources/js/Pages/Users/Index.tsx
```

### A request that asks for JSON

`Respond` answers the page's JSON to an Inertia visit — a request with an
`X-Inertia` header, which the Inertia client always sends — and the HTML page
to anything else, as the Inertia protocol says. A request whose `Accept`
prefers `application/json` but sends no `X-Inertia`, from `curl` or an API
client, gets the HTML page, rendered exactly as a browser's is with the same
root template data. Every page response carries `Vary: X-Inertia`, so a cache
keeps the two apart; answering by `Accept` too would make one URL two
documents that header cannot tell apart.

`c.WantsJSON()` decides the framework's own answers, which have no page to
render: an error, a failed validation, an unauthenticated request. So a
middleware that sets template data or shared props should set them for every
request that can reach a page, not skip the ones that prefer JSON, or those
pages render without them.

## Typed props

The props can be a struct instead of a map. Its `json` tags name the
page's top-level props, so the component receives exactly the keys
`json.Marshal` would write for it:

```go
import (
    "lemmego.org/inertia"

    "example.com/blog/internal/dto/articles"
)

// ShowPage is everything Articles/Show receives.
type ShowPage struct {
    Article  articles.Article     `json:"article"`
    Related  []articles.Article   `json:"related"`
    Notice   string               `json:"notice,omitempty"`
    Comments inertia.DeferProp    `json:"comments"`
    Stats    inertia.OptionalProp `json:"stats"`
}

func (h *ArticleHandler) Show(c app.Context) error {
    article, err := h.articles.Find(c, c.Param("id"))
    if err != nil {
        return err
    }
    return inertia.Respond(c, "Articles/Show", ShowPage{
        Article:  articles.ArticleFrom(article),
        Related:  articles.ArticlesFrom(h.articles.Related(c, article)),
        Comments: inertia.Defer(func() any { return h.comments.For(article) }),
        Stats:    inertia.Optional(func() any { return h.stats.For(article) }),
    })
}
```

`articles.Article` is a response DTO from
[`lemmego gen dto`](/docs/cli/#lemmego-gen-dto-name): the page struct says
which props a page has, and each DTO says what it exposes of a model. Keep
the page struct beside its handler.

The keys follow `encoding/json`'s rules: a field tagged `json:"-"` and an
unexported field are not sent, `omitempty` and `omitzero` leave a field out
whenever they would leave it out of `json.Marshal`'s output, the fields of an
embedded struct are promoted to the top level — so a base struct embedded in
every page struct gives each of them its fields — and `,string` encodes a
number or a boolean as a string.

Everything Inertia does with a prop works on a field as it does on the same
value under that key in a map:

- **Lazy values stay lazy.** A field holding `inertia.Optional`,
  `inertia.Defer` or a function (`func() any`, `func() (any, error)`, or
  either taking a `context.Context`) is not evaluated until the page asks
  for it, and a partial reload that leaves its key out never calls it. Give
  the field the wrapper's type — `inertia.OptionalProp`, `inertia.DeferProp`,
  `inertia.AlwaysProp`, `inertia.OnceProp`, `inertia.MergeProps`,
  `inertia.ScrollProp` — or `any`. A field typed as the result itself is
  computed when you build the struct. A function field left unset is sent as
  `null`.
- **Partial reloads** select fields by their JSON keys: `only: ["stats"]`
  reloads the field tagged `json:"stats"`.
- **Shared props** merge under the page's own, and on a clash the page wins,
  as it does with a map: a field tagged `json:"title"` beats
  `ShareProp("title", …)`.
- **Validation errors and flash data** arrive as `errors` and `flash`, as
  they do beside a map.

A pointer to a struct works the same way, and a nil pointer is a page with no
props of its own. A type with its own `MarshalJSON` is sent as that method
writes it, so none of its fields can be lazy. Anything that is not a map with
string keys or a struct makes `Respond` return an error naming the type.

The keys are worked out once per struct type and cached, so a typed page costs
a field read per prop rather than a pass over its tags on every request.

## Redirects

After a form submission, answer with a redirect. Each of these returns an
error, so a handler ends with it:

```go
// Server-side redirect
return inertia.Redirect(c, "/dashboard")

// To a named route, built as c.URL builds it
return inertia.RedirectRoute(c, "posts.show", post.ID)

// Back to the previous page
return inertia.Back(c)

// Leave the single-page app: a full page load (409 + X-Inertia-Location)
return inertia.Location(c, "https://example.com")
```

For PUT, PATCH, DELETE requests, the redirect uses HTTP 303 (See Other).

`Back` returns to the `Referer`. A request without one — a typed or
bookmarked address, a new tab, a browser whose referrer policy withholds it —
goes back to `/`, the usual `back()` behaviour.

The error is nil on success. It is `inertia.ErrNotRegistered` when the
application has no Inertia provider, and an error naming the problem for an
empty URL or, with `RedirectRoute`, a route name that does not exist.

To show a message on the page you redirect to, flash it first — see
[Flash messages](#flash-messages):

```go
c.Flash("success", "Post saved")
return inertia.Redirect(c, "/posts")
```

## Prop Types

Inertia supports several prop types through the inertia package:

### Optional Props

Only evaluated on partial reloads (when the prop is specifically requested):

```go
inertia.Respond(c, "Dashboard", map[string]any{
    "users":         users,
    "notifications": inertia.Optional(notifications),
})
```

### Always Props

Always included, even on partial reloads where not requested:

```go
map[string]any{
    "csrf_token": inertia.Always(token),
}
```

### Once Props

Sent only on the first visit:

```go
map[string]any{
    "onboarding": inertia.Once(tips),
}
```

### Deferred Props

Loaded asynchronously after the page renders:

```go
map[string]any{
    "users": inertia.Defer(loadUsers),
    "reports": inertia.Defer(loadReports, "analytics"),
}
```

Deferred props support groups for bundling related async loads. Use `.Merge()` to merge instead of overwrite:

```go
inertia.Defer(loadUsers).Merge()
```

### Merge Props

Values are merged with existing client-side data instead of replacing:

```go
map[string]any{
    "filters": inertia.Merge(currentFilters),
}
```

Also supports deep merging and append/prepend operations:

```go
inertia.DeepMerge(value)
inertia.Merge(value).Append("items")
inertia.Merge(value).Prepend("items")
inertia.Merge(value).Prepend()       // the whole value goes before the client's
inertia.Merge(value).MatchOn("page")
```

A merge appends unless told otherwise. `Prepend()` with no path puts the
whole new value before the client's, and `Append()` with none goes back to
appending.

The page lists the keys of its merging, prepending, deep-merging, matched
and deferred props for the client. Each list is sorted by key, so a page
renders to the same bytes every time — and a page given as a struct to the
same bytes as the map with the same props.

### Scroll Props

For infinite scrolling with pagination metadata:

```go
inertia.Respond(c, "Posts/Index", map[string]any{
    "items": inertia.Scroll(loadedItems,
        inertia.WithWrapper("data"),
        inertia.WithMetadata(inertia.ScrollMetadata{
            PageName:    "page",
            CurrentPage: 1,
            NextPage:    2,
        }),
    ),
})
```

### Props and transactions

A prop given as a function — on its own or inside one of the wrappers above —
runs when the page is rendered, each in a goroutine of its own. Three slow
props cost you the slowest of them, not all three added up.

Inside a transaction they take turns instead. If a middleware runs the request
in a transaction and switches `c` to it with `orm.UseTx`, as a tenant
middleware does, every query of every prop runs on that transaction's one
connection, and a connection runs one statement at a time. Don't worry about
arranging this: the props of a request in a transaction run one after another,
and which props run at all — on a partial reload, or for a deferred prop — is
decided exactly as before.

One case is yours to handle. Outside a transaction, a prop that opens one of
its own should pass the `ctx` it is given to `orm.Transaction`, not `c`. Given
`c`, the transaction switches the whole request to itself while the other
props are still running:

```go
"stats": func(ctx context.Context) (any, error) {
    var stats Stats
    err := orm.Transaction(ctx, func(ctx context.Context) error { // ctx, not c
        return loadStats(ctx, &stats)
    })
    return stats, err
},
```

## Validation errors

A validation error your handler returns reaches the page as
`page.props.errors`: the application redirects back with the messages under
each field's name.

```go
func Store(c app.Context) error {
    in, err := c.Validate[inputs.PostInput]()
    if err != nil {
        return err // back to the form, with page.props.errors filled
    }
    // ...
}
```

To set errors yourself before a redirect, use the `context.Context` helpers:

```go
ctx := c.RequestContext()

ctx = inertia.SetValidationError(ctx, "email", "This email is already taken.")
ctx = inertia.SetValidationErrors(ctx, inertia.ValidationErrors{"name": {"required"}})

errs := inertia.GetValidationErrors(ctx)
```

## Flash messages

Flash a message with `c.Flash` before you redirect, and the page the redirect
lands on receives it as `page.flash`:

```go
func Store(c app.Context) error {
    // ... save the post
    c.Flash("success", "Post saved")
    return inertia.Redirect(c, "/posts")
}
```

It is the application's flash, described on the [Session](/docs/session#flash-messages)
page: `c.FlashNow` shows a message on the page this request renders,
`c.Reflash` carries one over another redirect, and a handler reads one with
`c.Flashed[T](key)`. A redirect with `c.Redirect` works the same as
`inertia.Redirect`.

Inertia's own flash helpers write to the same place, so a message set either
way arrives in `page.flash`:

```go
ctx := inertia.SetFlashValue(c.RequestContext(), "message", "Welcome")
c.SetRequest(c.Request().WithContext(ctx))
```

When both set the same key, the value from `c.Flash` wins.

### Where flash data is kept

A flash, and validation errors sent with a redirect, belong to the request the
redirect lands on, which may be served by another instance and may follow a
sign-in that renewed the session id. So both are kept in the session, and you
need the session provider registered. Without a session, Inertia keeps its
validation errors in memory, which only works within one process, and
`c.Flash` has nowhere to write.

`inertia.NewSessionFlash(sess)` builds the session store directly, for
`inertia.WithFlashProvider`.

### Reading a flash message in the browser

This is the part that is easy to get wrong, and getting it wrong looks like
the feature not working at all.

**A flash message is not read from the page.** It is a real field of the page
object and it does arrive in the document — but at the top level as
`page.flash`, not `page.props.flash` — and Inertia writes the page through
history, which carries no flash, so that going back does not repeat a
message. `usePage()` can therefore hand you either side of that round trip
depending on timing: the same code returned an empty object in React and the
real message in Vue.

The supported client API is an event:

```ts
import { router } from "@inertiajs/core";

router.on("flash", (event) => {
  const flash = event.detail.flash;
  // flash.success, flash.error, …
});
```

Register the listener **before** `createInertiaApp`, in the client entry.
Inertia queues the first page's flash event in a microtask, so a listener
registered there catches it, including on a full document load. Raising
`props.initialPage.flash` in `setup` as well — the obvious belt and braces —
shows every such message twice.

`router.on` is a no-op when `typeof window === "undefined"`, so this is safe
in the SSR entry.

A generated project ships this already: `resources/js/lib/flash.ts` turns each
flash key into a toast, and the client entry calls it. The file imports no
framework and is byte-identical in the React and Vue overlays.

### A flash lasts one request

A flash belongs to the next request the browser sends for that session, and
that request takes it whether or not it shows it. Usually that is the page the
redirect lands on.

Don't worry about the requests a browser makes on the way. An image, a
stylesheet or a favicon fetched between the redirect and the page leaves the
flash alone (the browser labels those with `Sec-Fetch-Dest`), and so does a
`<Link prefetch>` request, which Inertia marks with `Purpose: prefetch`. A
client that sends neither header — curl, a test — takes the flash like a page.

## SSR (Server-Side Rendering)

Normally your React or Vue page is built in the browser, so the first thing a
visitor receives is an empty `<div>` and a bundle to run. Server-side
rendering runs that page in Node first and sends the finished HTML, which is
what a search engine reads and what a visitor sees before the bundle has
loaded.

It is on by default. Turn it off with `INERTIA_SSR=false`, or with
`cfg.SSR = false` in the provider's `Configure` hook.

### Which renderer answers

Two different things can render your pages, and knowing which one you are
using explains most of what you will see.

| | Where it runs | Needs a build | First render |
|---|---|---|---|
| **The Vite dev server** | `/__inertia_ssr` on your Vite port | no | slow — it compiles on demand |
| **The standalone renderer** | `node bootstrap/ssr/ssr.js` on `:13714`, or `INERTIA_SSR_PORT` | `pnpm build:ssr` | fast |

With no `INERTIA_SSR_URL`, the provider picks one for you: the Vite dev server
when `./public/hot` exists, and the standalone renderer otherwise. That is the right default in
production, where there is no hot file.

The standalone renderer listens on `INERTIA_SSR_PORT`, 13714 unless you set
it, and your application renders against `127.0.0.1` on the same port, so one
line in `.env` moves both ends. Give each project on a machine its own:

```shell
INERTIA_SSR_PORT=14714
```

In development you want the standalone renderer, and `lemmego dev` sets that
up for you — it starts the renderer whenever `bootstrap/ssr/ssr.js` exists and
points your application at it. Build the bundle once and you are done:

```shell
pnpm build:ssr
lemmego dev
```

From then on `dev` keeps it current: it runs `vite build --ssr --watch`
beside the renderer, which rebuilds the bundle a few seconds after each
component change, and runs the renderer under `node --watch`, which restarts it
on the new bundle. The server-rendered HTML follows your code the way the
browser does over HMR.

### Choosing a renderer yourself

Point renders anywhere with an environment variable, which beats both the
hot file and whatever `Options` configured:

```shell
INERTIA_SSR_URL=http://127.0.0.1:13714
```

It names the whole address, so with it set `INERTIA_SSR_PORT` is not
consulted — reach for it when the renderer is on another host, and for the
port alone when it is on this one.

Naming a renderer does not turn rendering on. `INERTIA_SSR` still decides
that, so you can keep an address configured and switch rendering off for an
afternoon:

```shell
INERTIA_SSR=false
```

In Go the same ideas are `cfg.SSRURL`, `cfg.SSRPort` and `cfg.SSR` in a
`Configure` hook, which wins over the options `WithSSRURL(url)`,
`WithSSRPort(port)`, `WithSSR()`, `WithoutSSR()` and `WithSSRAt(url)`.

### When a render fails

Outside production a failed render is a **500 with the reason**, so you find
out immediately. In production the page falls back to client rendering, so a
visitor still gets a page.

That strictness is why a browser global read during render — `window`,
`document`, `localStorage` — shows up as an error rather than as a mysteriously
empty page. Move that code into an effect.

Set `cfg.StrictSSR` in a `Configure` hook to choose either behaviour in any
environment. A test boot is lenient unless it asks for strictness with
`apptest.WithStrictSSR()`; see [Testing](/docs/testing/).

If you render through the Vite dev server, its first render after startup can
take tens of seconds while it compiles your pages, and it answers "not ready"
until then. Your application waits that out rather than reporting a failure,
so the first page is slow and then fine. A render against the standalone
renderer is bounded at three seconds, because it serves a bundle that was
finished before it started.

### The hot file in production

`./public/hot` is written by the Vite dev server while it runs, and it points
assets and server-side rendering at that server. A production application that
finds one refuses to boot with `inertia.ErrHotFileInProduction`, rather than
serving pages whose CSS and JavaScript point at a server that is not running.
Delete the file — `lemmego build` does — and keep it in `.gitignore`.

`apptest` sets `AllowHotFile` for every test App, so a test with
`APP_ENV=production` boots while your dev server is running.

### Managing the standalone renderer yourself

`lemmego dev` handles this for you. Reach for these when you are running the
renderer outside it — in a container, or beside a production deployment:

```shell
lemmego inertia-ssr start --port 13714 --host 127.0.0.1
lemmego inertia-ssr stop
lemmego inertia-ssr check
```

`check` has two depths. By default it establishes that the renderer is alive;
give the provider a props-free component and it checks that real
server-rendered markup comes back:

```go
inertia.WithSSRProbeComponent("Health/Probe")
```

### Watching a page in production

A probe proves the renderer works; it doesn't prove your pages do. A page that
throws during render falls back to client rendering, answers 200, and looks
correct to you while a crawler sees an empty document.

`inertia.SSRPageCheck` requests a real page through your application — its
routes, middleware, props and root template — and fails when the document
comes back without `data-server-rendered="true"`. Register it with your health
checks for a public page or two:

```go
a.HealthChecker().RegisterCheck("ssr:home", inertia.SSRPageCheck(a, inertia.SSRPage{Path: "/"}))
```

It isn't critical, so a failure makes `/health` report **degraded** rather
than unhealthy: the site still works for people, and nothing should restart it
over this. If your pages are served per host, set `SSRPage.Host` to one your
application answers on. With server-side rendering turned off the check fails
and says so, so register it where rendering is on.

`inertia.CheckSSRPage(ctx, handler, page)` runs the same check once, against
any `http.Handler`.

## Shared props

A prop every page needs — the signed-in user, the locale — is shared once
rather than passed by each handler. `ShareProp` shares one with every page the
application renders; `SetProps` and `SetProp`, usually from middleware, share
props with the pages of one request:

```go
inertia.Get(a).ShareProp("appName", "Blog")

type SharedProps struct {
    Auth          users.User           `json:"auth"`
    Notifications inertia.OptionalProp `json:"notifications"`
}

ctx := inertia.SetProps(c.RequestContext(), SharedProps{
    Auth:          users.UserFrom(user),
    Notifications: inertia.Optional(func() any { return unread(c) }),
})
c.SetRequest(c.Request().WithContext(ctx))
```

`SetProps` takes what `Respond` takes: a map, or a struct whose `json` tags
name the props (see [Typed props](#typed-props)). It has no error to return,
so props it cannot read make the page that request renders fail with the
error `Respond` would have returned.

Shared props merge under the page's own. On a clash the page's prop wins, and
a prop from `SetProps` or `SetProp` wins over one from `ShareProp`.

A shared value wrapped in `inertia.Optional`, `inertia.Defer`,
`inertia.Always`, `inertia.Once`, `inertia.Merge` or `inertia.Scroll` behaves
exactly as it does among the page's props: a shared `Always` is sent with a
partial reload that did not ask for it, a shared `Optional` or `Defer` is
evaluated only when the page asks for it, and so on. `GetProps` returns the
props as they were set.

## Context Helpers

Props, template data, and history settings use `context.Context` and return a new context:

```go
ctx := c.RequestContext()

// Props — see Shared props
ctx = inertia.SetProps(ctx, map[string]any{"key": "value"})
ctx = inertia.SetProp(ctx, "key", "value")
props := inertia.GetProps(ctx)

// Template data
ctx = inertia.SetTemplateData(ctx, map[string]any{"appName": "MyApp"})
ctx = inertia.SetTemplateDatum(ctx, "key", "value")
data := inertia.GetTemplateData(ctx)

// History
ctx = inertia.SetEncryptHistory(ctx, true)
ctx = inertia.ClearHistory(ctx)
```

## Vite Integration

Two modes are available:

### Basic (default)

Auto-detected from Vite hot file (development) or manifest file (production).
Your root template gets these functions without any setup:

| Function | Emits |
|---|---|
| `{{viteTags "resources/js/app.tsx"}}` | The `<script>` or `<link>` tags for an entry, from the dev server or the build manifest, with a `modulepreload` for each file a script imports |
| `{{ vitePreload (printf "resources/js/Pages/%s.tsx" .inertiaComponent) }}` | `modulepreload` tags for an entry that loads later, such as the current page, and everything it imports; nothing in development |
| `{{ viteReactRefresh }}` | The React refresh preamble — see [Vite](/docs/frontend/vite#react-fast-refresh) |
| `{{ vite "resources/js/app.tsx" }}` | Just the URL of an entry |

### Full Integration

Enable with preloading and CSP support:

```go
&inertia.Provider{
    Options: []inertia.Option{
        inertia.WithVite(
            inertia.WithEntryPoints("resources/js/app.tsx"),
            inertia.WithAggressivePreload(),
        ),
    },
}
```

Vite options: `WithEntryPoints`, `WithBuildManifest`, `WithHotFile`, `WithHotReloadPort`, `WithBuildDir`, `WithAggressivePreload`, `WithWaterfallPreload`, `WithIntegrity`, `WithoutPreloading`.

## Inertia DevTools

[Inertia DevTools](https://inertiajs.com/docs/devtools) is a browser
extension that adds a panel to your browser's developer tools. For every
Inertia visit it shows what the browser saw next to what your server did: the
props a page received, how long the request took, and which Go function
answered it.

Lemmego implements the server side of the extension's protocol, so there is
nothing to install or register on the server — the Inertia provider records
requests for you in development. On the client, you need `@inertiajs/*` 3.6 or
newer; its `dev` option defaults to Vite's development mode, so with a current
client the panel works as soon as you run `lemmego dev`. If your project has
an older client installed, update it:

```shell
pnpm update @inertiajs/core @inertiajs/react   # or @inertiajs/vue3
```

### What an entry shows

Each recorded request becomes an **entry**. An entry holds:

- the request type — `initial`, `navigate`, `partial`, `deferred`, `poll`,
  `prefetch`, `precognition`, or `http` for a plain request — and its timing;
- the request and response headers and bodies;
- the page's props and their values, with shared, deferred, merge, once and
  scroll props marked;
- the matched route and the function that handles it;
- the component's source file, so the extension can open it in your editor.

Follow-up requests — partial reloads, deferred props and polls — are grouped
under the visit that started them.

### Turning it on or off

With nothing configured, recording is on in every environment except
`production` and `test`, as read from `APP_ENV`. Set
`INERTIA_DEVTOOLS_ENABLED` to `true` or `false` to force it either way:

```shell
INERTIA_DEVTOOLS_ENABLED=false
```

You can also set it in code, with `cfg.DevTools` in a `Configure` hook, which
takes precedence over the variable. `DevToolsOptions` lets you skip paths you
don't want recorded, too:

```go
import (
    "lemmego.org/app"
    "lemmego.org/inertia"
)

func LoadProviders() []app.Provider {
    return []app.Provider{
        &inertia.Provider{
            Configure: func(cfg *inertia.Config, c *app.ConfigContext) {
                cfg.DevTools = true
            },
            DevTools: inertia.DevToolsOptions{
                Except: []string{"/health", "/webhooks/*"},
            },
        },
    }
}
```

A trailing `*` in `Except` matches a path prefix. The DevTools endpoints
themselves are never recorded, and neither are the browser's requests for
images, stylesheets and other assets.

### Reading entries outside development

The extension reads entries from two endpoints:

| Endpoint | Returns |
|---|---|
| `GET /_inertia/devtools/entries/{id}` | One entry, or `404` |
| `GET /_inertia/devtools/entries` | Entry summaries, newest first. Filter with `component`, `type` and `exclude` (comma-separated request types); page with `offset` and `limit` |

In development, anyone who can reach your application can read them. In any
other environment they answer `403` unless `Authorize` returns true — and with
no `Authorize`, they refuse everybody. If you turn recording on in a shared
staging environment, decide who may read it:

```go
&inertia.Provider{
    Configure: func(cfg *inertia.Config, c *app.ConfigContext) { cfg.DevTools = true },
    DevTools: inertia.DevToolsOptions{
        Authorize: func(c app.Context) bool {
            return isStaff(c) // your own check on the signed-in user
        },
    },
}
```

### Redaction

An entry holds request headers and props, so sensitive values are replaced
with `[REDACTED]` before it is stored. By default that covers the keys
`password`, `password_confirmation`, `current_password`, `token`, `_token`,
`access_token`, `refresh_token`, `secret`, `client_secret` and `api_key` in
props, bodies and query strings, and the headers `Cookie`, `Set-Cookie`,
`Authorization`, `Proxy-Authorization`, `X-XSRF-TOKEN` and `X-CSRF-TOKEN`.

`RedactKeys` and `RedactHeaders` replace those lists rather than adding to
them, so include the defaults you still want:

```go
inertia.DevToolsOptions{
    RedactKeys: []string{"password", "token", "_token", "secret", "ssn"},
}
```

Keys and headers are compared without regard to case.

### Storage and limits

Entries are kept in memory, in the process that served the request: 100 per
browser tab, for 24 hours. Change those with `Limit` and `TTL`. A restart
clears them, and if you run several instances behind a load balancer, each one
holds only the entries for the requests it served.

To add the discovery script before `</body>`, recording holds back the first
HTML page of a visit until it is complete. Inertia JSON responses, API
responses and streamed responses are sent as they are written.

## Testing

```go
import "lemmego.org/inertia"

func TestPageResponse(t *testing.T) {
    assertion := inertia.AssertFromReader(t, resp.Body)

    assertion.AssertComponent("Users/Index")
    assertion.AssertVersion("1.0")
    assertion.AssertURL("/users")
    assertion.AssertProps(map[string]any{"users": nil})
    assertion.AssertEncryptHistory(false)
    assertion.AssertClearHistory(false)
}
```

Also supports `AssertFromString(t, body)` and `AssertFromBytes(t, body)` for parsing from different sources. Works with both Inertia JSON responses and HTML responses with `data-page` script tags.

## Next steps

- [Vite integration](/docs/frontend/vite) — the dev server and production build
  behind it.
- [Testing](/docs/testing/) — asserting on the page object and its props.
- [Localization](/docs/localization/) — sharing your message catalogue with the
  browser.
