## When to use this skill

When adding or changing an Inertia page, or debugging a blank one.

## A 200 proves nothing

Inertia falls back to client rendering when the server-side render fails. The
page answers **200 and looks perfect to a human** while a crawler receives an
empty `<div id="app">"`. Check the body for `data-server-rendered="true"` and for
real markup inside the container — not the status code.

Outside production the SSR guard turns that into a 500 with the reason, which is
why development is strict and production is not.

## A page's props can be a struct

`inertia.Respond(c, "Articles/Show", ShowPage{...})` takes a struct, or a
pointer to one, as well as a map. Its `json` tags are the top-level props, by
`json.Marshal`'s rules: `json:"-"`, `omitempty`, `omitzero`, embedded structs
promoted. Fill it with response DTOs from `lemmego gen dto` and keep the page
struct beside its handler.

A field typed `inertia.OptionalProp`, `DeferProp`, `AlwaysProp`, `OnceProp`,
`MergeProps` or `ScrollProp`, or a `func() any` (or `any`), behaves exactly as
the value under that key in a map: not evaluated until the page or a partial
reload asks for it. A field typed as the result — `Stats StatsDTO` — is
computed when the struct is built, on every visit, so put expensive props
behind a wrapper type. The page's key wins over a shared prop of the same
name. A type with its own `MarshalJSON` has no lazy fields; anything that is
neither a string-keyed map nor a struct makes `Respond` return an error.

## X-Inertia decides JSON, not Accept

`Respond` answers JSON only to a request with `X-Inertia`. One that prefers
`application/json` without it is a document request and gets the HTML page,
with the same root template data. `c.WantsJSON()` is for the framework's own
answers — errors, validation, unauthenticated — so a middleware that sets
template data or shared props must not skip JSON-preferring requests, or
those pages render without them.

## Redirects return an error — return it

    c.Flash("success", "Post saved")
    return inertia.Redirect(c, "/posts")

`inertia.Redirect`, `inertia.Back`, `inertia.Location` and
`inertia.RedirectRoute(c, "posts.show", post.ID)` return `error`: nil,
`inertia.ErrNotRegistered` without the provider, or an error for an empty URL
or unknown route. A bare `inertia.Redirect(c, url)` statement still compiles
but drops that error, and the handler's `return nil` then answers an empty
200. Always `return` the call. `PUT`, `PATCH` and `DELETE` get 303.

## Flash messages: `c.Flash`, read as `page.flash`

`c.Flash(key, value)` keeps a value for the next request only; the page the
redirect lands on receives it as `page.flash` (top-level, **not**
`page.props.flash`). The client reads it with `router.on("flash", …)`
registered before `createInertiaApp` — a generated project's
`resources/js/lib/flash.ts` does this. `c.FlashNow` shows one on this
request's page, `c.Reflash()` carries one over another redirect, and
`c.Flashed[string]("success")` reads it in a handler. `inertia.SetFlashValue`
writes to the same session key, so do not mix in a second flash mechanism or
stash messages with `c.PutSession`. Flash needs the session provider.

A flash lasts exactly one request, read or not — a `<Link prefetch>` fired
between the redirect and the page takes it.

## Never touch a browser global during render

The renderer is Node: `window`, `document` and `localStorage` all throw. A page that
read `window.location.search` while rendering took down every request to it. Pass
what you need as a prop, or read it in `useEffect`, which never runs in the
renderer.

## The React refresh preamble comes from the hot file

Write `{{ viteReactRefresh }}` in `root.html`, before `viteTags`. It imports
`@react-refresh` from the dev server `public/hot` names, reading it on every
render, and emits nothing without a dev server. A hard-coded
`http://localhost:5173/@react-refresh` fails every page with
"@vitejs/plugin-react can't detect preamble" once Vite runs on another port —
and loads another project's runtime if one happens to be on 5173.

`middleware.CSRFToken(c)` is the session's token, for a
`<meta name="csrf-token">` tag or a shared prop. `VerifyCSRF` accepts it back as
`X-CSRF-TOKEN`, as many frontends send it, beside `X-XSRF-TOKEN` and
`_token`.

## Inertia DevTools works out of the box

The server half of the Inertia DevTools browser extension is built in: in
development every request gets an `X-Inertia-Devtools-Id`, the first page a
discovery script, and the extension reads entries from
`/_inertia/devtools/entries/{id}`. Nothing to install on the server; the
client needs `@inertiajs/*` 3.6 or newer, whose `dev` option defaults to Vite's
dev mode.

It is off in production. `INERTIA_DEVTOOLS_ENABLED`, or `cfg.DevTools` in the provider's
`Configure: func(cfg *inertia.Config, c *app.ConfigContext)` hook, forces it
either way, and outside development the entries are served only to whoever
`DevToolsOptions.Authorize` allows — nobody when it is nil, because an entry
holds request headers and props. Passwords, tokens, cookies and authorization
headers are redacted before an entry is stored; `RedactKeys`, `RedactHeaders`
and `Except` adjust that. Entries live in memory, 100 per browser tab for a
day.

## The title is rendered in Go

`lemmego/seo` writes the real `<title>` server-side, so Inertia's `<Head title>`
emits a **second** one. Update the tab title in an effect instead.

## Props and auth ordering

Shared props are resolved before the route's own middleware, so an eagerly
computed prop sees a signed-out viewer even for a signed-in person. Pass a
`func() any` closure so it resolves after auth.

## Shared props keep their wrappers

`ShareProp`, `SetProps` and `SetProp` honour `Optional`, `Defer`, `Always`,
`Once`, `Merge` and `Scroll` as a page does: a shared `Optional` is not on the
first render, only on a partial reload that asks for it. `SetProps` takes a
map or a struct, like `Respond`; props it cannot read fail the page render.
The page's own key wins over a shared one, and `SetProps` over `ShareProp`.
