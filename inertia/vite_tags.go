package inertia

import (
	"encoding/json"
	"html/template"
	"os"
	"path"
	"strings"
	"sync"
	"time"
)

// viteTags renders the markup an entry needs, which is not the same in
// development as in a build.
//
// A built stylesheet is a plain file and a <link> loads it. The dev server does
// not serve one: it compiles CSS into a JavaScript module that injects the
// styles at runtime, so it answers a request for a .css entry with
// Content-Type: text/javascript. A browser refuses to apply that as a
// stylesheet, which leaves the page unstyled until the application bundle has
// downloaded and run — the flash of unstyled content, and the more visible the
// slower the connection.
//
// Asking the dev server for the same entry with ?direct gets the compiled CSS
// with the right content type, so the <link> blocks rendering as it should and
// the page never paints unstyled. The module form is emitted too, because that
// is the one the dev server hot-updates when the CSS changes. Both carry the
// same rules, so loading both changes nothing except that the page is styled
// from the first paint.
func viteTags(hotPath, manifestPath, buildDir string) func(entries ...string) (template.HTML, error) {
	return func(entries ...string) (template.HTML, error) {
		if devBase := readViteHotURL(hotPath); devBase != "" {
			return devTags(devBase, entries), nil
		}
		return buildTags(manifestPath, buildDir, entries)
	}
}

func devTags(base string, entries []string) template.HTML {
	var out strings.Builder
	for _, entry := range entries {
		url := base + "/" + strings.TrimPrefix(entry, "/")
		if isStylesheet(entry) {
			// Render-blocking, correctly typed, so the first paint is styled.
			out.WriteString(`<link rel="stylesheet" href="` + template.HTMLEscapeString(url+"?direct") + `">`)
			out.WriteString("\n    ")
			// And the module the dev server hot-updates.
			out.WriteString(`<script type="module" src="` + template.HTMLEscapeString(url) + `"></script>`)
		} else {
			out.WriteString(`<script type="module" src="` + template.HTMLEscapeString(url) + `"></script>`)
		}
		out.WriteString("\n    ")
	}
	return template.HTML(out.String())
}

// manifestEntry is the part of a Vite manifest record this needs.
type manifestEntry struct {
	File    string   `json:"file"`
	CSS     []string `json:"css"`
	Imports []string `json:"imports"`
}

// cachedManifest is a parsed manifest and the file it was read from.
type cachedManifest struct {
	modified time.Time
	size     int64
	entries  map[string]manifestEntry
}

var manifestCache sync.Map // manifest path -> *cachedManifest

// loadManifest parses a build manifest once per build. A large application's
// manifest runs to megabytes, and a page asks for it more than once per
// render; the file is read again only when a new build has replaced it.
func loadManifest(manifestPath string) (map[string]manifestEntry, error) {
	info, err := os.Stat(manifestPath)
	if err != nil {
		return nil, err
	}
	if cached, ok := manifestCache.Load(manifestPath); ok {
		c := cached.(*cachedManifest)
		if c.modified.Equal(info.ModTime()) && c.size == info.Size() {
			return c.entries, nil
		}
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}
	var manifest map[string]manifestEntry
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, err
	}
	manifestCache.Store(manifestPath, &cachedManifest{modified: info.ModTime(), size: info.Size(), entries: manifest})
	return manifest, nil
}

func buildTags(manifestPath, buildDir string, entries []string) (template.HTML, error) {
	manifest, err := loadManifest(manifestPath)
	if err != nil {
		return "", err
	}

	var out strings.Builder
	seen := map[string]bool{}

	emitStylesheet := func(file string) {
		href := path.Join("/", buildDir, file)
		if seen[href] {
			return
		}
		seen[href] = true
		out.WriteString(`<link rel="stylesheet" href="` + template.HTMLEscapeString(href) + `">`)
		out.WriteString("\n    ")
	}

	for _, entry := range entries {
		record, ok := manifest[entry]
		if !ok {
			continue
		}

		// A JavaScript entry names the stylesheets it pulled in. Emitting them
		// as links means the browser fetches them in parallel with the script
		// and has them before first paint, rather than after the bundle runs.
		for _, css := range record.CSS {
			emitStylesheet(css)
		}

		if isStylesheet(entry) {
			emitStylesheet(record.File)
			continue
		}
		src := path.Join("/", buildDir, record.File)
		out.WriteString(`<script type="module" src="` + template.HTMLEscapeString(src) + `"></script>`)
		out.WriteString("\n    ")
		// What the entry imports statically, so the browser fetches it
		// alongside the entry instead of finding it only once the entry runs.
		writePreloads(&out, manifest, buildDir, record.Imports, seen)
	}
	return template.HTML(out.String()), nil
}

// vitePreload renders what a lazily loaded entry needs before it runs, as
// hints rather than scripts: a modulepreload for its chunk and everything it
// imports. Given the current page's component, it starts that page's code
// downloading with the application bundle, instead of after the bundle has
// run and asked for it. Its stylesheets are left to Vite's runtime, which
// adds them when the chunk is imported: the entry's tags already link the
// ones they share, and linking them here would link them twice. Nothing in
// development, where the dev server serves modules one by one.
func vitePreload(hotPath, manifestPath, buildDir string) func(entries ...string) (template.HTML, error) {
	return func(entries ...string) (template.HTML, error) {
		if readViteHotURL(hotPath) != "" {
			return "", nil
		}
		manifest, err := loadManifest(manifestPath)
		if err != nil {
			return "", err
		}
		var out strings.Builder
		seen := map[string]bool{}
		for _, entry := range entries {
			if _, ok := manifest[entry]; ok {
				writeModulePreloads(&out, manifest, buildDir, []string{entry}, seen)
			}
		}
		return template.HTML(out.String()), nil
	}
}

// writeModulePreloads emits a modulepreload for each of keys' chunks and,
// depth-first, the chunks they import.
func writeModulePreloads(out *strings.Builder, manifest map[string]manifestEntry, buildDir string, keys []string, seen map[string]bool) {
	for _, key := range keys {
		record, ok := manifest[key]
		if !ok {
			continue
		}
		href := path.Join("/", buildDir, record.File)
		if seen[href] {
			continue
		}
		seen[href] = true
		out.WriteString(`<link rel="modulepreload" href="` + template.HTMLEscapeString(href) + `">`)
		out.WriteString("\n    ")
		writeModulePreloads(out, manifest, buildDir, record.Imports, seen)
	}
}

// writePreloads emits a modulepreload for each of keys' chunks and,
// depth-first, the chunks they import, with the stylesheets each pulled in.
func writePreloads(out *strings.Builder, manifest map[string]manifestEntry, buildDir string, keys []string, seen map[string]bool) {
	for _, key := range keys {
		record, ok := manifest[key]
		if !ok {
			continue
		}
		href := path.Join("/", buildDir, record.File)
		if seen[href] {
			continue
		}
		seen[href] = true
		for _, css := range record.CSS {
			cssHref := path.Join("/", buildDir, css)
			if !seen[cssHref] {
				seen[cssHref] = true
				out.WriteString(`<link rel="stylesheet" href="` + template.HTMLEscapeString(cssHref) + `">`)
				out.WriteString("\n    ")
			}
		}
		out.WriteString(`<link rel="modulepreload" href="` + template.HTMLEscapeString(href) + `">`)
		out.WriteString("\n    ")
		writePreloads(out, manifest, buildDir, record.Imports, seen)
	}
}

func isStylesheet(entry string) bool {
	switch path.Ext(strings.SplitN(entry, "?", 2)[0]) {
	case ".css", ".scss", ".sass", ".less", ".styl", ".stylus", ".pcss", ".postcss":
		return true
	}
	return false
}

// viteReactRefresh is Laravel's @viteReactRefresh: the preamble
// @vitejs/plugin-react needs before any component loads, imported from the
// dev server the hot file names, and nothing when there is no dev server.
// A template hardcoding localhost:5173 broke the moment Vite ran on another
// port, and loaded some other project's refresh runtime when one was there.
func viteReactRefresh(hotPath string) func() template.HTML {
	return func() template.HTML {
		devBase := readViteHotURL(hotPath)
		if devBase == "" {
			return ""
		}
		return template.HTML(`<script type="module">
    import RefreshRuntime from '` + devBase + `/@react-refresh'
    RefreshRuntime.injectIntoGlobalHook(window)
    window.$RefreshReg$ = () => { }
    window.$RefreshSig$ = () => (type) => type
    window.__vite_plugin_react_preamble_installed__ = true
</script>`)
	}
}
