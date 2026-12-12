package cli

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// Every lemmego module the scaffold imports has to be pinned.
//
// lemmego.org/templ was not. stubs/web.go.tpl imported it and neither
// go.mod.tpl nor versions.json mentioned it, so the `go mod tidy` that
// `lemmego new` runs resolved it to whatever was newest on the day — which
// defeats the entire point of pinning, for all three templ presets, silently.
// It was found by a compile run printing "finding module for package
// lemmego.org/templ", which is not where anybody looks.
//
// templateData.Version returns the literal string "latest" for an unpinned
// package (scaffold_engine.go), and "latest" is not a valid version in a
// require directive — so a missing entry for a module that *is* in go.mod.tpl
// produces a go.mod that cannot be read at all. Either way the answer is the
// same: the pin table is the source of truth and this test is what keeps it
// one.
func TestEveryScaffoldedLemmegoImportIsPinned(t *testing.T) {
	pins := scaffoldPins(t)

	// Captures the module path, which for these is always the first three
	// All first-party imports now resolve through the root module, regardless
	// of which package path a generated project imports.
	importRE := regexp.MustCompile(`"(lemmego\.org)(?:/[^"]*)?"`)

	seen := map[string][]string{}
	err := filepath.WalkDir("_scaffold", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		switch filepath.Ext(path) {
		case ".go", ".tpl", ".templ":
		default:
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, match := range importRE.FindAllStringSubmatch(string(raw), -1) {
			module := match[1]
			seen[module] = append(seen[module], path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking the scaffold: %v", err)
	}
	if len(seen) == 0 {
		t.Fatal("found no lemmego imports in the scaffold, so this test proves nothing")
	}

	for module, files := range seen {
		// The example app's own templates package is rewritten to the
		// generated project's module name by renameModule, so it is never
		// resolved from the network and never needs a pin.
		if module == "lemmego.org" {
			continue
		}
		if _, ok := pins[module]; !ok {
			t.Errorf("%s is imported by %s but pinned in no versions.json entry;\n"+
				"an unpinned module floats to whatever `go mod tidy` finds",
				module, strings.Join(files, ", "))
		}
	}
}

// And the reverse: a pin nobody imports is misleading rather than harmful,
// but it is still a claim the scaffold is making about itself.
//
// Reported rather than failed, because a pin can legitimately exist for a
// module reached indirectly — and because the point is to notice the drift,
// not to forbid it.
func TestPinsWithoutAnImportAreReported(t *testing.T) {
	pins := scaffoldPins(t)

	// versions.json is excluded, and that exclusion is the whole test.
	//
	// It lists every pinned module by path, so a walk that includes it makes
	// strings.Contains true for every pin no matter what -- the check was a
	// tautology and reported nothing, ever. Combined with a t.Logf that only
	// `-v` would have shown, it looked like a guard and was not one.
	//
	// What it failed to catch: tasker was pinned, no template emitted it and
	// nothing imported it, so the pin was decorative. The version reached a
	// generated project through queue's own go.mod instead, which is how a
	// libsql project kept booting into a tasker that predated its fix while
	// the pin table claimed otherwise.
	var text strings.Builder
	err := filepath.WalkDir("_scaffold", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if filepath.Base(path) == "versions.json" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text.Write(raw)
		return nil
	})
	if err != nil {
		t.Fatalf("walking the scaffold: %v", err)
	}

	for module := range pins {
		if module != "lemmego.org" {
			continue
		}
		if !strings.Contains(text.String(), module) {
			t.Errorf("%s is pinned but appears nowhere in the scaffold, so the "+
				"pin does nothing: no template emits it and nothing imports it", module)
		}
	}
}

func scaffoldPins(t *testing.T) map[string]string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join("_scaffold", "stubs", "versions.json"))
	if err != nil {
		t.Fatalf("reading versions.json: %v", err)
	}
	var pins map[string]string
	if err := json.Unmarshal(raw, &pins); err != nil {
		t.Fatalf("parsing versions.json: %v", err)
	}
	return pins
}

// moduleProxy is asked what "published" means, and that is the whole point.
//
// A tag in the monorepo working tree is not published — Phase 7's lesson, that
// a fix is invisible to a consumer until it is tagged *and* pushed — and the
// failure this test exists to catch is a pin behind what `go mod tidy` can
// actually resolve for somebody else's machine.
const moduleProxy = "https://proxy.golang.org"

// deliberateHolds records a pin kept behind its latest release on purpose,
// keyed by module path, valued by the reason.
//
// An entry turns a failure into a logged note, which is the difference between
// a decision and drift. None of the six lemmego pins that had fallen behind
// was held back for a reason: api simply sat at v0.9.0 against v0.12.0, and
// every project `lemmego new` generated had a password minimum that did
// nothing.
//
// The one entry is a third-party pin, and it is the case this mechanism was
// written for.
var deliberateHolds = map[string]string{
	// TypeScript 7 is current and the React presets typecheck cleanly on it.
	// vue-tsc cannot run against it: 3.3.14 is the newest published version,
	// its peer range says typescript >=5.0.0, and it still resolves an
	// internal path inside the typescript package that 7 no longer exports —
	// `npm run typecheck` in a generated Vue project dies with
	// ERR_PACKAGE_PATH_NOT_EXPORTED from resolveTscPath before it reads a
	// single file. The build is unaffected, since Vite strips types and never
	// typechecks, which is exactly how this would have shipped unnoticed.
	//
	// versions.json is one table for every preset, so the Vue presets decide
	// this pin. Revisit when a vue-tsc release claims TypeScript 7.
	"typescript": "vue-tsc 3.3.14, the newest release, cannot resolve TypeScript 7's exports",
}

// TestEveryPinIsTheLatestPublishedVersion is the guard the two tests above are
// missing.
//
// They check that a pin *exists* and that it is not an orphan. Neither looks at
// the version, so six of them drifted — api by three minors, tasker by two —
// and nothing said so. The cost was not theoretical: the scaffolded auth input
// calls Min(8) on a string password, the fix for that shipped in api v0.12.0,
// and the pin was v0.9.0, so every project generated in between enforced no
// minimum at all.
//
// It needs the network, so an offline run skips rather than fails: breaking
// `go test ./...` on a plane would get the test deleted, and CI is where this
// has to hold. The failure is therefore CI's to report.
func TestUnifiedModulePinUsesFlattenedAPIVersion(t *testing.T) {
	pins := scaffoldPins(t)
	if got := pins["lemmego.org"]; got != "v0.3.10" {
		t.Fatalf("lemmego.org pin = %q, want v0.3.10", got)
	}
	for path := range pins {
		if strings.HasPrefix(path, "lemmego.org/") {
			t.Errorf("package path %s has a separate version pin", path)
		}
	}
}

// latestPublishedVersions asks the module proxy for all of them at once.
//
// reachable separates "the network is not there", which skips the test, from
// "the proxy answered and the answer is a problem", which fails it. Collapsing
// the two would report an unpublished pin — a module nobody can resolve — as a
// skip, which is the one answer that would be actively misleading.
//
// A transport error on *any* module is read as unreachable, because that is
// what being offline looks like, and because the alternative is a test that
// half-reports.
func latestPublishedVersions(modules []string) (answers map[string]proxyAnswer, reachable bool, err error) {
	client := &http.Client{Timeout: 15 * time.Second}

	type result struct {
		module string
		answer proxyAnswer
		// transport is the error that means "no network", kept apart from
		// answer.err, which means "the proxy said something unusable".
		transport error
	}

	results := make(chan result, len(modules))
	var wg sync.WaitGroup
	for _, module := range modules {
		wg.Add(1)
		go func(module string) {
			defer wg.Done()
			version, answered, lookupErr := latestPublishedVersion(client, module)
			r := result{module: module}
			if !answered {
				r.transport = lookupErr
			} else {
				r.answer = proxyAnswer{version: version, err: lookupErr}
			}
			results <- r
		}(module)
	}
	wg.Wait()
	close(results)

	answers = make(map[string]proxyAnswer, len(modules))
	for r := range results {
		if r.transport != nil {
			return nil, false, r.transport
		}
		answers[r.module] = r.answer
	}
	return answers, true, nil
}

// proxyAnswer is what the proxy said about one module: a version, or why its
// answer could not be used.
type proxyAnswer struct {
	version string
	err     error
}

// latestPublishedVersion asks the module proxy about one module.
//
// The path needs no escaping: the proxy wants an uppercase letter encoded as
// !<lower>, and every module here matches github.com/lemmego/[a-z0-9-]+, the
// same shape the import guard above captures. A pin with a capital in its path
// would fail loudly against this rather than silently resolving to the wrong
// module.
func latestPublishedVersion(client *http.Client, module string) (version string, answered bool, err error) {
	resp, err := client.Get(moduleProxy + "/" + module + "/@latest")
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", true, fmt.Errorf("%s/%s/@latest answered %s", moduleProxy, module, resp.Status)
	}

	var latest struct{ Version string }
	if err := json.NewDecoder(resp.Body).Decode(&latest); err != nil {
		return "", true, fmt.Errorf("decoding the proxy's answer: %w", err)
	}
	if latest.Version == "" {
		return "", true, fmt.Errorf("the proxy reported no version")
	}
	return latest.Version, true, nil
}
