package cli

import (
	"crypto/sha256"
	"encoding/hex"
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
