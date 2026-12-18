package provider

import (
	"errors"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/media"
	fsprovider "lemmego.org/providers/fs"
)

func TestConfigFromEnvDefaults(t *testing.T) {
	env := config.MapEnv(nil)
	cfg := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	want := Config{MaxPixels: media.DefaultMaxPixels, MaxBytes: media.DefaultMaxBytes, Quality: media.DefaultQuality}
	if cfg != want || cfg != DefaultConfig() {
		t.Errorf("config = %+v, want %+v", cfg, want)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

func TestConfigFromEnvReadsEveryVariable(t *testing.T) {
	env := config.MapEnv(map[string]string{"MEDIA_DISK": "public", "MEDIA_MAX_PIXELS": "-1", "MEDIA_MAX_BYTES": "1048576", "MEDIA_QUALITY": "90"})
	cfg := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	if want := (Config{Disk: "public", MaxPixels: -1, MaxBytes: 1 << 20, Quality: 90}); cfg != want {
		t.Errorf("config = %+v, want %+v", cfg, want)
	}
}

// A typo used to be a warning and the default; it is a boot problem now, as
// is a quality the encoder refuses and a disk the application does not have.
func TestUnusableValuesAreBootProblems(t *testing.T) {
	a := app.Configure(app.WithEnv(map[string]string{
		"MEDIA_MAX_BYTES": "20MB", "MEDIA_QUALITY": "150", "MEDIA_DISK": "uploads", "STORAGE_PATH": t.TempDir(), "FILESYSTEM_DISK": "",
	}))
	a.WithProviders([]app.Provider{&fsprovider.Provider{}, &Provider{}})
	err := a.Boot()
	var problems config.Problems
	if !errors.As(err, &problems) {
		t.Fatalf("Boot() = %v, want problems", err)
	}
	keys := map[string]bool{}
	for _, p := range problems {
		keys[p.Key] = true
	}
	for _, key := range []string{"MEDIA_MAX_BYTES", "MEDIA_QUALITY", "MEDIA_DISK"} {
		if !keys[key] {
			t.Errorf("no problem for %s; got %v", key, problems)
		}
	}
}

// The precedence flip, pinned: a Configure hook beats MEDIA_DISK, where the
// Disk field it replaces lost to it.
func TestAConfigureHookBeatsMEDIA_DISK(t *testing.T) {
	var seen string
	p := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) {
		seen = cfg.Disk
		cfg.Disk = "public"
	}}
	a := app.Configure(
		app.WithEnv(map[string]string{"MEDIA_DISK": "local", "STORAGE_PATH": t.TempDir(), "FILESYSTEM_DISK": ""}),
		app.WithOverride(func(cfg *Config) { cfg.Quality = 70 }),
	)
	a.WithProviders([]app.Provider{&fsprovider.Provider{}, p})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	if seen != "local" {
		t.Errorf("the hook saw disk %q, want MEDIA_DISK's", seen)
	}
	if cfg := app.Get[*Config](a); cfg.Disk != "public" || cfg.Quality != 70 {
		t.Errorf("resolved = %+v, want the hook's disk and the override's quality", cfg)
	}
	if _, ok := app.Lookup[*media.Manager](a); !ok {
		t.Error("no manager was registered")
	}
}
