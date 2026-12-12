package traefik

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func newRoutes(t *testing.T, cfg Config) (*Routes, string) {
	t.Helper()
	if cfg.Dir == "" {
		cfg.Dir = filepath.Join(t.TempDir(), "dynamic")
	}
	if cfg.ServiceURL == "" {
		cfg.ServiceURL = "http://nginx:80"
	}
	routes, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return routes, cfg.Dir
}

func TestNewRequiresADirectoryAndAService(t *testing.T) {
	if _, err := New(Config{ServiceURL: "http://app:8080"}); err == nil {
		t.Error("New accepted a configuration with no directory")
	}
	if _, err := New(Config{Dir: t.TempDir()}); err == nil {
		t.Error("New accepted a configuration with nowhere to send traffic")
	}
}

// The file an earlier deployment wrote for the same hostname, byte for byte,
// so a directory it left behind is managed rather than duplicated.
func TestWriteProducesTheConventionalFile(t *testing.T) {
	routes, dir := newRoutes(t, Config{})
	if err := routes.Write("Feedback.Example.com"); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "custom-feedback-example-com.yml"))
	if err != nil {
		t.Fatal(err)
	}
	want := "http:\n" +
		"  routers:\n" +
		"    custom-feedback-example-com:\n" +
		"      rule: \"Host(`feedback.example.com`)\"\n" +
		"      entryPoints:\n" +
		"        - websecure\n" +
		"      tls: {}\n" +
		"      service: custom-feedback-example-com-service\n" +
		"  services:\n" +
		"    custom-feedback-example-com-service:\n" +
		"      loadBalancer:\n" +
		"        servers:\n" +
		"          - url: \"http://nginx:80\"\n"
	if string(body) != want {
		t.Fatalf("file =\n%s\nwant\n%s", body, want)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(leftovers) != 0 {
		t.Fatalf("temporary files left behind: %v", leftovers)
	}
}

func TestACertResolverAndEntryPointsAreWritten(t *testing.T) {
	routes, dir := newRoutes(t, Config{CertResolver: "letsencrypt", EntryPoints: []string{"web", "websecure"}})
	if err := routes.Write("help.example.com"); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(filepath.Join(dir, "custom-help-example-com.yml"))
	for _, want := range []string{"        - web\n        - websecure\n", "      tls:\n        certResolver: letsencrypt\n"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("file lacks %q:\n%s", want, body)
		}
	}
}

// Whatever a customer typed as their domain ends up in a file name and a
// Traefik rule, so anything that is not a hostname is refused.
func TestWriteRefusesWhatIsNotAHostname(t *testing.T) {
	routes, dir := newRoutes(t, Config{})
	for _, host := range []string{"", "localhost", "../../etc/passwd.com", "a.com`) || Host(`b.com", "bad_host.com", "-a.com", strings.Repeat("a", 250) + ".com"} {
		if err := routes.Write(host); err == nil {
			t.Errorf("Write(%q) was accepted", host)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("refused hostnames left files: %v", entries)
	}
}

func TestRemoveAndExists(t *testing.T) {
	routes, _ := newRoutes(t, Config{})
	if err := routes.Write("a.example.com"); err != nil {
		t.Fatal(err)
	}
	if !routes.Exists("A.example.com") {
		t.Fatal("Exists is false for a written route")
	}
	if err := routes.Remove("a.example.com"); err != nil {
		t.Fatal(err)
	}
	if routes.Exists("a.example.com") {
		t.Fatal("Exists is true after Remove")
	}
	// Removing what is not there is not an error: the route is already gone.
	if err := routes.Remove("a.example.com"); err != nil {
		t.Fatalf("second Remove = %v", err)
	}
}

// List reads each hostname from its rule, because the file name cannot be
// turned back into one: custom-a-b-com is a-b.com or a.b.com.
func TestListReadsHostnamesFromTheRules(t *testing.T) {
	routes, dir := newRoutes(t, Config{})
	for _, host := range []string{"a-b.com", "a.b.com"} {
		if err := routes.Write(host); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "custom-garbage.yml"), []byte("not a route"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "traefik.yml"), []byte("static config"), 0o644); err != nil {
		t.Fatal(err)
	}

	hosts, unreadable, err := routes.List()
	if err != nil {
		t.Fatal(err)
	}
	// a-b.com and a.b.com share a file name, so the second write replaced
	// the first, and List says which one is actually routed.
	if !reflect.DeepEqual(hosts, []string{"a.b.com"}) {
		t.Errorf("hosts = %v, want [a.b.com]", hosts)
	}
	if !reflect.DeepEqual(unreadable, []string{"custom-garbage.yml"}) {
		t.Errorf("unreadable = %v, want the garbage file and not traefik.yml", unreadable)
	}
}

// Reconcile converges the directory on the verified hostnames: it adds what
// is missing, removes what is no longer wanted and anything unreadable, and
// leaves files it does not own alone.
func TestReconcileConvergesOnTheHostnamesGiven(t *testing.T) {
	routes, dir := newRoutes(t, Config{})
	for _, host := range []string{"keep.example.com", "stale.example.com"} {
		if err := routes.Write(host); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "custom-garbage.yml"), []byte("not a route"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "middlewares.yml"), []byte("someone else's"), 0o644); err != nil {
		t.Fatal(err)
	}

	written, removed, err := routes.Reconcile([]string{"keep.example.com", "new.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if written != 1 || removed != 2 {
		t.Errorf("written=%d removed=%d, want 1 and 2", written, removed)
	}
	hosts, unreadable, _ := routes.List()
	if !reflect.DeepEqual(hosts, []string{"keep.example.com", "new.example.com"}) || len(unreadable) != 0 {
		t.Errorf("after Reconcile hosts=%v unreadable=%v", hosts, unreadable)
	}
	if _, err := os.Stat(filepath.Join(dir, "middlewares.yml")); err != nil {
		t.Errorf("Reconcile touched a file it does not own: %v", err)
	}

	// A second run with the same hostnames changes nothing.
	written, removed, err = routes.Reconcile([]string{"keep.example.com", "new.example.com"})
	if err != nil || written != 0 || removed != 0 {
		t.Errorf("second Reconcile = %d, %d, %v; want nothing to do", written, removed, err)
	}
}

func TestReconcileRefusesABadHostnameBeforeRemovingAnything(t *testing.T) {
	routes, _ := newRoutes(t, Config{})
	if err := routes.Write("keep.example.com"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := routes.Reconcile([]string{"not a host"}); err == nil {
		t.Fatal("Reconcile accepted a bad hostname")
	}
	if !routes.Exists("keep.example.com") {
		t.Fatal("a refused Reconcile removed routes")
	}
}

func TestRouterName(t *testing.T) {
	if got := RouterName(" Feedback.Example.COM "); got != "custom-feedback-example-com" {
		t.Fatalf("RouterName = %q", got)
	}
}
