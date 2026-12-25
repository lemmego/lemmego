---
title: Vite Integration
type: docs
prev: docs/frontend/inertia
next: docs/frontend/mobile-contributions
weight: 44
sidebar:
  open: true
---

Browsers cannot read your TypeScript, and they should not download forty
separate files. So something has to turn your source into a few small files a
browser can use — compiling TypeScript to JavaScript, resolving imports,
bundling it together and shrinking it. That job is called **building your
assets**, and Lemmego uses [Vite](https://vitejs.dev/) to do it.

Vite also runs while you work, and that is the part you will notice. Save a
component and the change appears in the browser immediately, without a
refresh and without losing what you had typed into the form. That is **hot
module replacement**: Vite swaps just the module you changed into the running
page.

You get two commands. `lemmego dev` runs Vite alongside your Go application
while you work; `lemmego build` produces the optimised files you deploy.

## Configuration

The generated project includes a `vite.config.js`:

```js
import { defineConfig } from 'vite';
import lemmego from '@lemmego/vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';

export default defineConfig({
  plugins: [
    lemmego({
      input: ['resources/js/app.tsx'],
      refresh: true,
    }),
    react(),
    tailwindcss(),
  ],
});
```

### Entry Points

The main entry point is `resources/js/app.tsx` (React) or `resources/js/app.js` (Vue).

The Lemmego plugin also preserves the paths consumed by the Go integration:

- `public/hot` contains the development server URL.
- `public/build/manifest.json` describes production browser assets.
- `bootstrap/ssr/ssr.js` is the standalone Inertia renderer.

Install the plugin with:

```shell
pnpm add -D @lemmego/vite
```

The generated project already includes it. The plugin currently targets Vite 8.

## Package Frontend Contributions

Go modules can ship a `lemmego.frontend.json` manifest containing pages and
other frontend metadata. Before Vite starts, the CLI discovers manifests from
compiled dependencies and writes `.lemmego/frontend.generated.json`:

```shell
lemmego frontend sync
```

The plugin exposes the result through virtual modules:

```ts
import { pages } from 'virtual:lemmego/pages';
import { modules } from 'virtual:lemmego/modules';
```

Page keys are Inertia names such as `Scheduling/Shifts` and their values are
lazy import functions. Applications should combine them with their local page
glob and resolve them with:

```ts
import { resolvePageComponent } from '@lemmego/vite/inertia-helpers';
```

The declarations for these virtual modules are included by
`@lemmego/vite/client`. The generated `.lemmego/` directory is build metadata
and should remain ignored by Git.

If a module manifest declares `peerDependencies`, install those packages in the
host application's `package.json`. `lemmego frontend sync` warns when a peer
package is missing from the host manifest; it does not edit `package.json` or
the package-manager lockfile. Use npm package names and semantic version ranges;
local paths and Git dependencies are not accepted for Marketplace releases.
The warning is non-blocking so backend-only builds can still include the Go
module without installing its web UI.

A module's source is outside the host's project root — in the Go module cache
once installed — so a bare import such as `react` cannot be found by walking up
from the source file. `@lemmego/vite` adds the module's framework runtime
(`react` and `react-dom`, or `vue`) and every declared peer to Vite's
`resolve.dedupe`, which resolves them from the host's `node_modules` instead.
That list is the whole contract: a package the module's source imports must be
its framework runtime or a declared peer, including packages every Lemmego
host happens to have, such as `@inertiajs/react`. The Marketplace release check
builds contributed pages against exactly that set, so an undeclared import
fails review rather than a customer's build.

## Development

Run the dev server:

```shell
npm run dev
```

This starts Vite's dev server. The `lemmego dev` command automatically detects `package.json` and starts Vite alongside the Go application, templ and — for an Inertia project with a built SSR bundle — the Inertia renderer.

### Server-side rendering and the dev server

Vite can render your Inertia pages itself, on `/__inertia_ssr`. It is
convenient, because there is nothing to build, and slow, because it compiles
your pages on demand the first time anyone asks.

So when something else is already rendering, the generated `vite.config.js`
turns that endpoint off:

```js
inertia(command === "build" || !process.env.INERTIA_SSR_URL ? {} : { ssr: false })
```

`lemmego dev` sets `INERTIA_SSR_URL` when it starts the standalone renderer,
so this looks after itself. Leaving the endpoint on costs more than an unused
route: Vite loads every page component when the dev server starts, on the same
thread that serves your stylesheet, and your first page load waits behind it.

The `command === "build"` half matters too — the plugin is what builds
`bootstrap/ssr/ssr.js` in the first place, so it stays fully enabled for
`vite build --ssr`.

### Hot Module Replacement

Changes to `resources/js/` and `resources/css/` files are instantly reflected in the browser without a full page reload.

### React Fast Refresh

React's hot reloading needs a short script — the **preamble** — on the page
before any component loads. Put `{{ viteReactRefresh }}` in your root template
just before your scripts, and you get it:

```html
{{ viteReactRefresh }}
{{viteTags "resources/js/app.tsx"}}
```

It reads `public/hot` on every render and imports the refresh runtime from the
dev server named there, whatever port Vite chose. When no dev server is running
— in production, or before you start Vite — it emits nothing, so you can leave
it in the template. A scaffolded React project already has it.

If you see "@vitejs/plugin-react can't detect preamble" in the browser console,
your template is missing this line or has a hard-coded
`http://localhost:5173/@react-refresh` import in its place. Replace that block
with `{{ viteReactRefresh }}`. A Vue project needs neither.

## Production Build

Build assets for production:

```shell
lemmego build
```

Or run Vite directly:

```shell
npm run build
```

The built assets are output to `public/build/` with a `manifest.json`:

```json
{
  "resources/js/app.tsx": {
    "file": "assets/app-abc123.js",
    "isEntry": true,
    "src": "resources/js/app.tsx"
  },
  "resources/css/app.css": {
    "file": "assets/app-xyz789.css",
    "src": "resources/css/app.css"
  }
}
```

## Root Layout

The Inertia root layout is in `resources/views/root.html`. In a React
project it looks like this:

```html
<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    {{ viteReactRefresh }}
    {{viteTags "resources/css/app.css" "resources/js/app.tsx"}}
    {{ vitePreload (printf "resources/js/Pages/%s.tsx" .inertiaComponent) }}
    {{ .seoHead }}
    {{ .inertiaHead }}
</head>
<body class="font-sans antialiased">
{{ .inertia }}
</body>
</html>
```

`viteTags` writes the tags for an entry: from the dev server while Vite is
running, and from `public/build/manifest.json` otherwise. For a script it also
writes a `modulepreload` for each file the script imports, so the browser
fetches them together instead of one after another. Name every entry in one
call: a stylesheet the script imports and a stylesheet entry of its own are
then linked once, not twice. A module script runs after the page is parsed
wherever it appears, so putting it in `<head>` only starts its download sooner.

`vitePreload` names a page's own code before the application bundle asks for
it: `.inertiaComponent` is the page being rendered, and the tags are a
`modulepreload` for its chunk and everything it imports. Its stylesheets are
left to Vite, which adds them when the page loads, so none is linked twice.
Without it, the page's code is requested only once the bundle has downloaded
and run. Match the path to where your pages live. Both emit nothing extra while
the dev server runs.

`viteReactRefresh` is the [React preamble](#react-fast-refresh); a Vue
template leaves it out.

The tags name your build at `/build/`, the base `@lemmego/vite` builds for.
Vite's runtime fetches a lazy chunk's dependencies from that base, so tags
naming the same files at another URL would have the browser download each one
twice.

## Tailwind CSS

The generated project includes Tailwind CSS v4 configured via the Vite plugin. Styles are in `resources/css/app.css`:

```css
@import "tailwindcss" source("../");

.input { @apply border rounded px-3 py-2; }
.btn-primary { @apply bg-blue-500 text-white px-4 py-2 rounded; }
```

### Where Tailwind looks for class names

`source("../")` is doing real work, so leave it there. Without it Tailwind
scans your whole project for class names, and a Lemmego project fills up with
files it has no reason to read — the file cache driver writes one per entry
under `storage/`, and a real application reached 83,000 of them. Tailwind read
all of them on every stylesheet build, which in development means every time
Vite invalidates the module. Measured at a 375px viewport: **9.6 seconds per
build, against 0.054 seconds with the scan narrowed.**

If your stylesheet suddenly takes seconds to load in development, this is the
first thing to check.

Keep classes somewhere outside `resources/`? Add it:

```css
@import "tailwindcss" source("../");
@source "../../internal/views";
```

Reaching for `@source not` to exclude a directory won't help — it filters what
the scan returns rather than stopping the scan, and measures slower than doing
nothing.

## Package Manager

The project uses `pnpm` by default with a `pnpm-workspace.yaml` for monorepo support. You can use `npm` or `yarn` as alternatives.

## Next steps

- [Deployment](/docs/deployment/) — building assets for production.
- [CLI & generators](/docs/cli/) — the `ssr` and build commands that drive it.
