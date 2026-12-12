package cli

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// The release download host. A variable so a test can point it at a server of
// its own; nothing else changes it.
var (
	upgradeReleasesURL = "https://github.com/lemmego/lemmego/releases"
	upgradeHTTPClient  = &http.Client{Timeout: 5 * time.Minute}
)

var (
	upgradeVersion string
	upgradeForce   bool
)

// upgradeCmd replaces this binary with a released one: the latest, or the
// version asked for. It is what re-running the installer did, without the
// toolchain prompts, and it fetches the same assets the installer does.
var upgradeCmd = &cobra.Command{
	Use:     "upgrade",
	Aliases: []string{"update"},
	Short:   "Replace this lemmego binary with the latest release, or --version",
	Long: `Downloads a released lemmego binary for this platform, checks it against the
checksum published beside it, runs it once to confirm it works here, and puts it
in place of the binary you ran.

  lemmego upgrade                    # the latest release
  lemmego upgrade --version v0.3.7   # a specific one, older versions included

Projects pin the framework in go.mod separately; upgrading the CLI does not
change them.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		target, err := os.Executable()
		if err != nil {
			return fmt.Errorf("upgrade: find this binary: %w", err)
		}
		// Replace the file a symlink such as /usr/local/bin/lemmego points
		// at, not the link.
		if resolved, err := filepath.EvalSymlinks(target); err == nil {
			target = resolved
		}
		return runUpgrade(cmd.Context(), cmd.OutOrStdout(), target, upgradeVersion, upgradeForce)
	},
}

// runUpgrade installs the requested release, or the latest, at target.
func runUpgrade(ctx context.Context, out io.Writer, target, requested string, force bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	wanted, err := upgradeTargetVersion(ctx, requested)
	if err != nil {
		return err
	}
	current := resolveVersion()
	if current == wanted && !force {
		fmt.Fprintf(out, "lemmego %s is already installed at %s.\n", wanted, target)
		return nil
	}

	fmt.Fprintf(out, "Downloading lemmego %s for %s/%s\n", wanted, runtime.GOOS, runtime.GOARCH)
	staged, err := downloadRelease(ctx, wanted, runtime.GOOS, runtime.GOARCH, filepath.Dir(target))
	if err != nil {
		return err
	}
	defer os.Remove(staged) // a no-op once it has been renamed into place

	if err := checkStagedBinary(ctx, staged, wanted); err != nil {
		return err
	}
	if err := replaceBinary(staged, target); err != nil {
		return err
	}
	fmt.Fprintf(out, "Upgraded %s from %s to %s.\n", target, current, wanted)
	return nil
}

// releaseTag is what a tag looks like. Checked before the version goes into a
// URL or a file name, and a bare 0.3.7 is read as v0.3.7.
var releaseTag = regexp.MustCompile(`^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

func normaliseReleaseTag(version string) (string, error) {
	version = strings.TrimSpace(version)
	if version != "" && !strings.HasPrefix(version, "v") {
		version = "v" + version
	}
	if !releaseTag.MatchString(version) {
		return "", fmt.Errorf("upgrade: %q is not a release version such as v0.3.7", version)
	}
	return version, nil
}

// upgradeTargetVersion is the version asked for, or the latest release's.
func upgradeTargetVersion(ctx context.Context, requested string) (string, error) {
	if strings.TrimSpace(requested) != "" {
		return normaliseReleaseTag(requested)
	}
	return latestReleaseTag(ctx)
}

// latestReleaseTag follows GitHub's /releases/latest redirect, as the
// installer does, rather than calling the API: the redirect has no rate limit
// for anonymous callers, and the API's is sixty requests an hour per address.
func latestReleaseTag(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, upgradeReleasesURL+"/latest", nil)
	if err != nil {
		return "", err
	}
	client := *upgradeHTTPClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("upgrade: find the latest release: %w", err)
	}
	resp.Body.Close()
	location := resp.Header.Get("Location")
	_, tag, found := strings.Cut(location, "/releases/tag/")
	if resp.StatusCode/100 != 3 || !found {
		return "", fmt.Errorf("upgrade: find the latest release: %s answered %s with no release to follow; pass --version",
			upgradeReleasesURL+"/latest", resp.Status)
	}
	return normaliseReleaseTag(tag)
}

// releaseAssetName is the binary the release workflow publishes for a
// platform: lemmego-v0.3.7-darwin-arm64, with .exe on Windows.
func releaseAssetName(version, goos, goarch string) string {
	name := "lemmego-" + version + "-" + goos + "-" + goarch
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

// downloadRelease fetches a release binary and its checksum into dir, which
// is the target's own directory so the final rename stays on one filesystem
// and is atomic. It returns the staged file's path.
//
// The checksum is required. It is the MD5 the release workflow publishes:
// over TLS from the same host it guards against a truncated or corrupted
// download, which is the failure that would otherwise leave a broken lemmego
// on the PATH, not against a compromised release.
func downloadRelease(ctx context.Context, version, goos, goarch, dir string) (string, error) {
	asset := releaseAssetName(version, goos, goarch)
	base := upgradeReleasesURL + "/download/" + version + "/" + asset

	checksum, err := fetchChecksum(ctx, base+".md5")
	if err != nil {
		return "", err
	}

	body, err := upgradeGet(ctx, base)
	if err != nil {
		return "", err
	}
	defer body.Close()

	staged, err := os.CreateTemp(dir, ".lemmego-upgrade-*")
	if err != nil {
		return "", fmt.Errorf("upgrade: cannot write beside %s (%w); re-run with the permissions that directory needs, or use the installer", dir, err)
	}
	hash := md5.New()
	_, copyErr := io.Copy(io.MultiWriter(staged, hash), body)
	closeErr := staged.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		os.Remove(staged.Name())
		return "", fmt.Errorf("upgrade: download %s: %w", asset, err)
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != checksum {
		os.Remove(staged.Name())
		return "", fmt.Errorf("upgrade: %s failed its checksum: expected %s, got %s", asset, checksum, got)
	}
	if err := os.Chmod(staged.Name(), 0o755); err != nil {
		os.Remove(staged.Name())
		return "", fmt.Errorf("upgrade: make %s executable: %w", asset, err)
	}
	return staged.Name(), nil
}

var md5Hex = regexp.MustCompile(`\b[0-9a-f]{32}\b`)

func fetchChecksum(ctx context.Context, url string) (string, error) {
	body, err := upgradeGet(ctx, url)
	if err != nil {
		return "", err
	}
	defer body.Close()
	text, err := io.ReadAll(io.LimitReader(body, 4096))
	if err != nil {
		return "", fmt.Errorf("upgrade: read %s: %w", url, err)
	}
	sum := md5Hex.FindString(strings.ToLower(string(text)))
	if sum == "" {
		return "", fmt.Errorf("upgrade: %s holds no checksum", url)
	}
	return sum, nil
}

func upgradeGet(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := upgradeHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("upgrade: download %s: %w", url, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, fmt.Errorf("upgrade: %s does not exist; check the version, and that a release is published for %s/%s",
			url, runtime.GOOS, runtime.GOARCH)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("upgrade: download %s: %s", url, resp.Status)
	}
	return resp.Body, nil
}

// checkStagedBinary runs the new binary's --version before it replaces this
// one. A binary that cannot run here — the wrong architecture, a libc it
// cannot load, a quarantined file — fails now, while the old one is still in
// place to report it.
func checkStagedBinary(ctx context.Context, path, version string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("upgrade: the downloaded binary does not run here (%w): %s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), version) {
		return fmt.Errorf("upgrade: the downloaded binary reports %q, not %s", strings.TrimSpace(string(out)), version)
	}
	return nil
}

// replaceBinary puts staged in place of target. A rename over a running
// executable is allowed on Unix — the running process keeps the old inode —
// so it is one atomic step there. Windows refuses to overwrite a running
// executable but lets it be renamed, so the old one is moved aside first and
// removed on the next upgrade.
func replaceBinary(staged, target string) error {
	if runtime.GOOS != "windows" {
		if err := os.Rename(staged, target); err != nil {
			return fmt.Errorf("upgrade: replace %s: %w", target, err)
		}
		return nil
	}
	old := target + ".old"
	_ = os.Remove(old)
	if err := os.Rename(target, old); err != nil {
		return fmt.Errorf("upgrade: move %s aside: %w", target, err)
	}
	if err := os.Rename(staged, target); err != nil {
		_ = os.Rename(old, target)
		return fmt.Errorf("upgrade: replace %s: %w", target, err)
	}
	return nil
}
