package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginArtifactVerificationRejectsZipThatDiffersFromApproval(t *testing.T) {
	root := t.TempDir()
	goModPath := filepath.Join(root, "go.mod")
	zipPath := filepath.Join(root, "plugin.zip")
	goMod := []byte("module example.com/acme/plugin\n\ngo 1.27\n")
	zip := []byte("reviewed plugin archive")
	if err := os.WriteFile(goModPath, goMod, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zipPath, zip, 0o600); err != nil {
		t.Fatal(err)
	}
	modHash := sha256.Sum256(goMod)
	approved := approvedMarketplaceRelease{
		ModSHA256: hex.EncodeToString(modHash[:]),
		ZipSHA256: strings.Repeat("0", sha256.Size*2),
	}
	err := verifyMarketplaceModuleArtifacts(downloadedModule{GoMod: goModPath, Zip: zipPath}, approved)
	if err == nil || !strings.Contains(err.Error(), "does not match the approved Marketplace release") {
		t.Fatalf("verification error = %v; want an approved-release hash mismatch", err)
	}
}

func TestPluginArtifactVerificationAcceptsApprovedFiles(t *testing.T) {
	root := t.TempDir()
	goModPath := filepath.Join(root, "go.mod")
	zipPath := filepath.Join(root, "plugin.zip")
	goMod := []byte("module example.com/acme/plugin\n\ngo 1.27\n")
	zip := []byte("reviewed plugin archive")
	if err := os.WriteFile(goModPath, goMod, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zipPath, zip, 0o600); err != nil {
		t.Fatal(err)
	}
	approved := approvedMarketplaceRelease{
		ModSHA256: sha256Hex(goMod),
		ZipSHA256: sha256Hex(zip),
	}
	if err := verifyMarketplaceModuleArtifacts(downloadedModule{GoMod: goModPath, Zip: zipPath}, approved); err != nil {
		t.Fatalf("verify approved artifacts: %v", err)
	}
}

func TestPluginArtifactVerificationReportsUnreadableFilesAndGoModMismatch(t *testing.T) {
	root := t.TempDir()
	goModPath := filepath.Join(root, "go.mod")
	zipPath := filepath.Join(root, "plugin.zip")
	goMod := []byte("module example.com/acme/plugin\n\ngo 1.27\n")
	zip := []byte("reviewed plugin archive")
	if err := os.WriteFile(goModPath, goMod, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zipPath, zip, 0o600); err != nil {
		t.Fatal(err)
	}
	approved := approvedMarketplaceRelease{ModSHA256: sha256Hex(goMod), ZipSHA256: sha256Hex(zip)}
	tests := []struct {
		name       string
		downloaded downloadedModule
		approved   approvedMarketplaceRelease
		wantError  string
	}{
		{name: "missing go.mod", downloaded: downloadedModule{GoMod: filepath.Join(root, "missing.mod"), Zip: zipPath}, approved: approved, wantError: "hashing downloaded plugin go.mod"},
		{name: "go.mod mismatch", downloaded: downloadedModule{GoMod: goModPath, Zip: zipPath}, approved: approvedMarketplaceRelease{ModSHA256: strings.Repeat("0", sha256.Size*2), ZipSHA256: approved.ZipSHA256}, wantError: "go.mod does not match"},
		{name: "missing archive", downloaded: downloadedModule{GoMod: goModPath, Zip: filepath.Join(root, "missing.zip")}, approved: approved, wantError: "hashing downloaded plugin archive"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := verifyMarketplaceModuleArtifacts(test.downloaded, test.approved)
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("verification error = %v; want substring %q", err, test.wantError)
			}
		})
	}
}

func TestMarketplaceArtifactHashValidation(t *testing.T) {
	valid := strings.Repeat("a", sha256.Size*2)
	for _, test := range []struct {
		name  string
		value string
		want  bool
	}{
		{name: "64 hexadecimal characters", value: valid, want: true},
		{name: "too short", value: valid[:len(valid)-2]},
		{name: "non-hexadecimal", value: strings.Repeat("z", sha256.Size*2)},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := validSHA256(test.value); got != test.want {
				t.Fatalf("validSHA256(%q) = %t; want %t", test.value, got, test.want)
			}
		})
	}
}

func TestResolveApprovedMarketplaceReleaseArtifactsRequiresHashes(t *testing.T) {
	modHash := strings.Repeat("a", sha256.Size*2)
	zipHash := strings.Repeat("b", sha256.Size*2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/marketplace/plugin-releases/resolve" || r.URL.Query().Get("module") != "example.com/acme/plugin" || r.URL.Query().Get("version") != "v1.2.3" {
			t.Errorf("unexpected approval request: %s", r.URL.String())
		}
		_, _ = io.WriteString(w, `{"release":{"module":"example.com/acme/plugin","version":"v1.2.3","mod_sha256":"`+modHash+`","zip_sha256":"`+zipHash+`"}}`)
	}))
	defer server.Close()
	oldClient := marketplaceHTTPClient
	marketplaceHTTPClient = server.Client()
	t.Cleanup(func() { marketplaceHTTPClient = oldClient })
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	approved, err := resolveApprovedMarketplaceReleaseArtifacts(context.Background(), base, "example.com/acme/plugin", "v1.2.3")
	if err != nil {
		t.Fatalf("resolve approved artifacts: %v", err)
	}
	if approved.Module != "example.com/acme/plugin" || approved.Version != "v1.2.3" || approved.ModSHA256 != modHash || approved.ZipSHA256 != zipHash {
		t.Fatalf("resolved approval = %#v", approved)
	}
}

func TestResolveApprovedMarketplaceReleaseArtifactsRejectsMissingHashes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"release":{"module":"example.com/acme/plugin","version":"v1.2.3","mod_sha256":"not-a-hash","zip_sha256":""}}`)
	}))
	defer server.Close()
	oldClient := marketplaceHTTPClient
	marketplaceHTTPClient = server.Client()
	t.Cleanup(func() { marketplaceHTTPClient = oldClient })
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = resolveApprovedMarketplaceReleaseArtifacts(context.Background(), base, "example.com/acme/plugin", "v1.2.3"); err == nil || !strings.Contains(err.Error(), "valid artifact hashes") {
		t.Fatalf("invalid artifact hashes error = %v", err)
	}
}

func sha256Hex(value []byte) string {
	hash := sha256.Sum256(value)
	return hex.EncodeToString(hash[:])
}
