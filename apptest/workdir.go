package apptest

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"lemmego.org/app"
)

// A Lemmego application resolves several paths relative to its project: the
// Inertia root template (resources/views/root.html), the Vite manifest
// (public/build/manifest.json), the local filesystem disk (./storage), mail
// templates, the i18n catalogue. In production the working directory is the
// project root, because that is where the binary is started, and those
// paths resolve against it.
//
// Under `go test ./internal/...` the working directory is the package
// directory, so every one of those lookups would fail — and the Inertia
// provider's failure is a panic at boot, not a degraded page. The harness
// used to t.Chdir to the project root for every test. The working directory
// is one per process, though, and t.Chdir refuses (panics) in a parallel
// test for exactly that reason.
//
// So the harness finds the project root once, and gives every App it as
// app.Config.Root, which every module resolves its paths against. The
// process's working directory is never changed, and any number of Apps —
// parallel or not, with one root or several — each find their own files.
//
// Code of the application's own that opens a project-relative path with
// os.Open("resources/...") still resolves it against the working directory.
// Resolve it with the application's configuration instead —
// app.ConfigFrom(ctx).Path("resources/...") — or, for a test that cannot be
// changed yet, ask for WithChdir, which keeps the test sequential.

// projectRoot is the nearest go.mod above the working directory the test
// binary started in, found once: every App in the process agrees on it, and
// a test that changes directory later does not move it.
var projectRoot = sync.OnceValues(findProjectRoot)

// findProjectRoot walks up from the working directory to the nearest go.mod,
// which is the directory a Lemmego binary is started from.
func findProjectRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errNoProjectRoot
		}
		dir = parent
	}
}

type noProjectRootError struct{}

func (noProjectRootError) Error() string {
	return "no go.mod found above the working directory, so the project root is unknown"
}

var errNoProjectRoot = noProjectRootError{}

// rootFor is the root an App gets: WithProjectRoot's, else the project root,
// else "" — the working directory — with a note in the test's log.
func rootFor(t *testing.T, o *options) string {
	t.Helper()
	if o.projectRoot != "" {
		abs, err := filepath.Abs(o.projectRoot)
		if err != nil {
			t.Fatalf("apptest: WithProjectRoot(%q): %v", o.projectRoot, err)
		}
		return abs
	}
	root, err := projectRoot()
	if err != nil {
		t.Logf("apptest: %v — paths resolve against the working directory; "+
			"a provider that reads a project-relative path may fail", err)
		return ""
	}
	return root
}

// rootOption gives the App its root as app.Config.Root. A hook rather than
// an override, so a test's own Override of *app.Config still has the last
// word.
func rootOption(root string) app.OptFunc {
	return app.WithAppConfig(func(cfg *app.Config, _ *app.ConfigContext) {
		if cfg.Root == "" {
			cfg.Root = root
		}
	})
}

// WithProjectRoot sets the directory the application's project-relative
// paths resolve against. Use it when the project root is not the nearest
// go.mod — a monorepo with the application in a subdirectory, say — or to
// boot against a fixture directory. The working directory is not changed.
func WithProjectRoot(dir string) Option {
	return func(o *options) { o.projectRoot = dir }
}

// WithChdir also changes the process's working directory to the project
// root for the duration of the test, with t.Chdir, for application code
// that opens project-relative paths itself rather than through
// app.Config.Path.
//
// The working directory is one per process, so a test that asks for this
// cannot run in parallel: t.Chdir panics in one marked t.Parallel(). Prefer
// resolving the path through the application's configuration and leaving
// this off.
func WithChdir() Option {
	return func(o *options) { o.chdir = true }
}
