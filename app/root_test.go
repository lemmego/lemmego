package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// The application's files are found under Config.Root rather than the
// working directory, so a test in a package directory — or two tests in
// parallel, which cannot each have a working directory of their own — reach
// the project's public/ without changing directory.
func TestPublicFilesAreServedFromTheApplicationsRoot(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"one", "two"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			for _, dir := range []string{"public", filepath.Join("public", "build", "assets")} {
				if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			files := map[string]string{
				filepath.Join("public", "note.txt"):                name,
				filepath.Join("public", "favicon.ico"):             "icon-" + name,
				filepath.Join("public", "build", "assets", "a.js"): "js-" + name,
			}
			for file, body := range files {
				if err := os.WriteFile(filepath.Join(root, file), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			handler := Configure(WithAppConfig(func(cfg *Config, _ *ConfigContext) { cfg.Root = root })).Handler()
			for path, want := range map[string]string{"/public/note.txt": name, "/favicon.ico": "icon-" + name, "/build/assets/a.js": "js-" + name} {
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
				if response.Code != http.StatusOK || response.Body.String() != want {
					t.Errorf("GET %s = %d %q, want 200 %q from %s", path, response.Code, response.Body.String(), want, root)
				}
			}
		})
	}
}

func TestPathResolvesAgainstRoot(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "srv", "app")
	cases := []struct {
		root, in, want string
	}{
		{"", "public", "public"},
		{root, "public/build", filepath.Join(root, "public", "build")},
		{root, "./storage", filepath.Join(root, "storage")},
		{root, "/var/data", "/var/data"},
		{root, "", ""},
	}
	for _, c := range cases {
		cfg := &Config{Root: c.root}
		if got := cfg.Path(c.in); got != c.want {
			t.Errorf("Config{Root: %q}.Path(%q) = %q, want %q", c.root, c.in, got, c.want)
		}
	}
	if got := (*Config)(nil).Path("public"); got != "public" {
		t.Errorf("nil Config.Path = %q", got)
	}
}
