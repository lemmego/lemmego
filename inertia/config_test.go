package inertia

import (
	"os"
	"path/filepath"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
)

func TestConfigFromEnvDefaults(t *testing.T) {
	env := config.MapEnv(nil)
	cfg := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	if cfg != DefaultConfig() {
		t.Errorf("config = %+v, want %+v", cfg, DefaultConfig())
	}
	if !cfg.SSR || !cfg.StrictSSR || !cfg.DevTools || cfg.SSRURL != "" || cfg.RootTemplate != InertiaRootTemplatePath {
		t.Errorf("development defaults = %+v", cfg)
	}
	if prod := ConfigFromEnv(config.MapEnv(map[string]string{"APP_ENV": "production"})); !prod.SSR || prod.StrictSSR || prod.DevTools {
		t.Errorf("production defaults = %+v, want rendering on, lenient, no DevTools", prod)
	}
}

func TestConfigFromEnvReadsEveryVariable(t *testing.T) {
	env := config.MapEnv(map[string]string{EnvSSR: "false", EnvSSRURL: "http://127.0.0.1:13714", EnvDevTools: "false"})
	cfg := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	if cfg.SSR || cfg.SSRURL != "http://127.0.0.1:13714" || cfg.DevTools {
		t.Errorf("config = %+v", cfg)
	}
}

func TestValidateRefusesARendererThatIsNotAURL(t *testing.T) {
	cfg := DefaultConfig()
	cfg.SSRURL = "127.0.0.1:13714"
	cfg.RootTemplate = ""
	var problems config.Problems
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate accepted an SSR address without a scheme and an empty root template")
	} else if ps, ok := err.(config.Problems); !ok || len(ps) != 2 {
		t.Fatalf("Validate() = %v (%T), want two problems", err, problems)
	}
}

// bootSSR boots the provider over env and returns the instance it built.
func bootSSR(t *testing.T, env map[string]string, p *Provider, opts ...app.OptFunc) (*Inertia, *Config) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join(dir, "public", "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "public", "build", "manifest.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root.html")
	if err := os.WriteFile(root, []byte("<html><body>{{ .inertia }}</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"APP_ENV": "test", EnvSSR: "", EnvSSRURL: "", EnvDevTools: ""}
	for key, value := range env {
		vars[key] = value
	}
	hook := p.Configure
	p.Configure = func(cfg *Config, c *app.ConfigContext) {
		cfg.RootTemplate = root
		if hook != nil {
			hook(cfg, c)
		}
	}
	a := app.Configure(append([]app.OptFunc{app.WithEnv(vars)}, opts...)...)
	a.WithProviders([]app.Provider{p})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	return Get(a), app.Get[*Config](a)
}

// Rendering on the server is the default now, so the scaffold can stop
// asking for it — and INERTIA_SSR=false still turns it off, whatever Options
// asked for, as it did when the environment was read last.
func TestINERTIA_SSRBeatsTheDefaultAndOptions(t *testing.T) {
	if in, _ := bootSSR(t, nil, &Provider{}); !in.cfg.SSREnabled {
		t.Error("server-side rendering is off with nothing set, want on by default")
	}
	in, cfg := bootSSR(t, map[string]string{EnvSSR: "false"}, &Provider{Options: []Option{WithSSR()}})
	if in.cfg.SSREnabled || cfg.SSR {
		t.Errorf("INERTIA_SSR=false left rendering on (instance %v, config %v)", in.cfg.SSREnabled, cfg.SSR)
	}
	in, _ = bootSSR(t, map[string]string{EnvSSRURL: "http://127.0.0.1:13714"}, &Provider{Options: []Option{WithSSRAt("http://elsewhere:1")}})
	if in.cfg.SSRURL != "http://127.0.0.1:13714" {
		t.Errorf("SSR URL = %q, want INERTIA_SSR_URL's", in.cfg.SSRURL)
	}
}

// defaults < env < Configure < overrides, and the instance is built from
// the result.
func TestConfigureHookPrecedence(t *testing.T) {
	var seen bool
	p := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) {
		seen = cfg.SSR
		cfg.SSR = true
		cfg.StrictSSR = true
	}}
	in, cfg := bootSSR(t, map[string]string{EnvSSR: "false", "APP_ENV": "production"}, p,
		app.WithOverride(func(cfg *Config) { cfg.StrictSSR = false }))
	if seen {
		t.Error("the hook did not see INERTIA_SSR=false")
	}
	if !cfg.SSR || !in.cfg.SSREnabled {
		t.Error("the hook's SSR=true lost to the environment")
	}
	if cfg.StrictSSR || in.StrictSSR() {
		t.Error("the override's StrictSSR=false lost to the hook")
	}
}
