package cli

import (
	"fmt"
	"io"
	"io/ioutil"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ScanStr scans the given input
func ScanStr(input *string, label string) {
	fmt.Print(fmt.Sprintf("Enter the %s name: ", label))
	_, err := fmt.Scanln(input)
	if err != nil {
		log.Fatal(fmt.Sprintf("Error reading %s name:", label), err)
	}
}

// CopyFile is a helper function to copy a file
func CopyFile(src, dst string) error {
	sourceFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer sourceFile.Close()

	destinationFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer destinationFile.Close()

	_, err = io.Copy(destinationFile, sourceFile)
	if err != nil {
		return err
	}
	//err = os.Chmod(dst, 0644) // Set the file permissions
	//if err != nil {
	//	return err
	//}
	//
	// Copy file info (like modification times)
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	return os.Chtimes(dst, info.ModTime(), info.ModTime())
}

// CopyDir copies the src dir to dst
func CopyDir(src string, dst string) error {
	entries, err := ioutil.ReadDir(src)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(dst, 0755); err != nil {
		return err
	}

	for _, entry := range entries {
		sourcePath := filepath.Join(src, entry.Name())
		destPath := filepath.Join(dst, entry.Name())

		if entry.IsDir() {
			err = CopyDir(sourcePath, destPath)
			if err != nil {
				return err
			}
		} else {
			// Check if the destination file exists
			if _, err := os.Stat(destPath); err == nil {
				// If the file exists, remove it before copying
				if err := os.Remove(destPath); err != nil {
					return fmt.Errorf("failed to remove existing destination file: %v", err)
				}
			}
			err = CopyFile(sourcePath, destPath)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// RemoveDirs removes the list of given directories
func RemoveDirs(dirPath string, dirNames []string) {
	fmt.Println("> Cleaning up...")
	for _, dirName := range dirNames {
		if err := os.RemoveAll(filepath.Join(dirPath, dirName)); err != nil {
			fmt.Println("Warning: Unable to remove .git directory:", err)
		}
	}
}

// EnsureBinary ensures the git binary is present in the system
func EnsureBinary(binary string) {
	// Check if the given binary is installed
	if _, err := lookPath(binary); err != nil {
		log.Fatal(fmt.Sprintf("Error: %s must be installed to use this command.", binary))
	}
}

var lookPath = exec.LookPath

// HasBinary returns if the given binary is installed in the system
func HasBinary(binary string) bool {
	if _, err := exec.LookPath(binary); err != nil {
		return false
	}
	return true
}

// DirPath returns the full directory path for a directory name
func DirPath(dirname string) string {
	currentDir, _ := os.Getwd()
	return filepath.Join(currentDir, dirname)
}

// EnsureEmptyDir ensures the directory in which the project should be created is empty
func EnsureEmptyDir(dirname string) {
	if err := ensureEmptyDir(dirname); err != nil {
		log.Fatal(err)
	}
}

func ensureEmptyDir(dirname string) error {
	dirPath, err := validateDestination(dirname)
	if err != nil {
		return err
	}
	created, err := validateDestinationContents(dirPath)
	if err != nil {
		return err
	}
	if created {
		fmt.Printf("> Creating new directory: %s\n", dirname)
	}
	return nil
}

func validateDestinationContents(dirPath string) (bool, error) {
	if _, err := os.Lstat(dirPath); os.IsNotExist(err) {
		if err := os.MkdirAll(dirPath, 0755); err != nil {
			return false, fmt.Errorf("creating destination: %w", err)
		}
		return true, nil
	} else if err != nil {
		return false, fmt.Errorf("checking destination: %w", err)
	}

	info, err := os.Stat(dirPath)
	if err != nil {
		return false, fmt.Errorf("checking destination: %w", err)
	}
	if !info.IsDir() {
		return false, fmt.Errorf("the destination must be a directory")
	}
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return false, fmt.Errorf("reading destination: %w", err)
	}
	if len(entries) > 0 {
		return false, fmt.Errorf("the directory must be empty to create a new project")
	}
	return false, nil
}

func validateDestination(dirname string) (string, error) {
	if strings.TrimSpace(dirname) == "" {
		return "", fmt.Errorf("destination must not be empty")
	}
	if filepath.IsAbs(dirname) || filepath.VolumeName(dirname) != "" {
		return "", fmt.Errorf("destination must be a relative path")
	}

	clean := filepath.Clean(dirname)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("destination must remain within the current directory")
	}

	dirPath := DirPath(clean)
	current := DirPath("")
	for _, component := range strings.Split(clean, string(filepath.Separator)) {
		if component == "" {
			continue
		}
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("destination must not contain symbolic links")
			}
			continue
		}
		if os.IsNotExist(err) {
			break
		}
		return "", fmt.Errorf("checking destination: %w", err)
	}
	return dirPath, nil
}

// HasDirectory returns true if a directory exists and false otherwise
func HasDirectory(dirPath string) bool {
	if _, err := os.Stat(dirPath); os.IsNotExist(err) {
		return false
	}
	return true
}

// CreateDirIfNotExists creates a directory if it does not exist
func CreateDirIfNotExists(dirPath string) {
	if _, err := os.Stat(dirPath); os.IsNotExist(err) {
		err := os.MkdirAll(dirPath, 0755)
		if err != nil {
			log.Fatal("Error creating directory:", err)
		}
	}
}

// RunCommand runs a command in a specific directory
func RunCommand(dirPath string, command string, args ...string) {
	output, err := runCommand(dirPath, command, args...)
	if len(output) > 0 {
		fmt.Printf("%s\n", output)
	}
	if err != nil {
		log.Fatalf("command %s %v failed: %v\n%s", command, args, err, output)
	}
}

var runCommand = func(dirPath string, command string, args ...string) ([]byte, error) {
	cmd := exec.Command(command, args...)
	cmd.Dir = dirPath
	return cmd.CombinedOutput()
}

const scaffoldCacheDir = ".cache/lemmego/scaffold"
const scaffoldRepoOwner = "lemmego"
const scaffoldRepoName = "cli"
const scaffoldRepoBranch = "main"

var scaffoldHTTPClient = &http.Client{Timeout: 30 * time.Second}
var scaffoldVersionURL = fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s/_scaffold/VERSION", scaffoldRepoOwner, scaffoldRepoName, scaffoldRepoBranch)
var scaffoldTarballURL = fmt.Sprintf("https://api.github.com/repos/%s/%s/tarball/%s", scaffoldRepoOwner, scaffoldRepoName, scaffoldRepoBranch)

func embeddedScaffoldOnly() bool {
	// The scaffold ships in the same versioned module as the CLI. Loading a
	// separate repository's latest templates can make an older CLI execute a
	// template whose data contract it does not implement.
	return true
}

// scaffoldCache returns the path to the local scaffold cache directory.
func scaffoldCache() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, scaffoldCacheDir)
}

// scaffoldCacheVersion returns the cached scaffold version string, or "".
func scaffoldCacheVersion() string {
	cacheDir := scaffoldCache()
	if cacheDir == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(cacheDir, "VERSION"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// fetchLatestScaffold attempts to download the latest scaffold from GitHub main
// into the local cache. Returns true if a newer version was fetched, false if
// the cache is already current or if the fetch fails (non-fatal).
func fetchLatestScaffold() bool {
	cacheDir := scaffoldCache()
	if cacheDir == "" {
		return false
	}

	// Fetch remote VERSION
	resp, err := scaffoldHTTPClient.Get(scaffoldVersionURL)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}

	remoteVersionBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return false
	}
	remoteVersion := strings.TrimSpace(string(remoteVersionBytes))
	if remoteVersion == "" {
		return false
	}

	// Compare with cached version
	if scaffoldCacheVersion() == remoteVersion && dirExists(filepath.Join(cacheDir, "_scaffold")) {
		return false
	}

	// Download tarball from GitHub
	req, err := http.NewRequest("GET", scaffoldTarballURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "application/vnd.github.v3.raw")

	resp2, err := scaffoldHTTPClient.Do(req)
	if err != nil {
		return false
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		return false
	}

	cacheParent := filepath.Dir(cacheDir)
	if err := os.MkdirAll(cacheParent, 0755); err != nil {
		return false
	}
	// Stage the complete replacement beside the live cache so failed updates
	// cannot remove or partially overwrite a usable cache.
	tmpDir, err := os.MkdirTemp(cacheParent, ".scaffold-stage-*")
	if err != nil {
		return false
	}
	defer os.RemoveAll(tmpDir)

	// Download and extract using system tar
	tarPath, err := os.CreateTemp("", "scaffold-*.tar.gz")
	if err != nil {
		return false
	}
	defer os.Remove(tarPath.Name())

	if _, err := io.Copy(tarPath, resp2.Body); err != nil {
		return false
	}
	tarPath.Close()

	// Extract
	cmd := exec.Command("tar", "-xzf", tarPath.Name(), "-C", tmpDir, "--strip-components=1")
	if err := cmd.Run(); err != nil {
		return false
	}

	if !dirExists(filepath.Join(tmpDir, "_scaffold")) {
		return false
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "VERSION"), []byte(remoteVersion), 0644); err != nil {
		return false
	}

	backupDir := cacheDir + ".old"
	_ = os.RemoveAll(backupDir)
	hadCache := false
	if _, err := os.Lstat(cacheDir); err == nil {
		hadCache = true
		if err := os.Rename(cacheDir, backupDir); err != nil {
			return false
		}
	}
	if err := os.Rename(tmpDir, cacheDir); err != nil {
		if hadCache {
			_ = os.Rename(backupDir, cacheDir)
		}
		return false
	}
	if hadCache {
		_ = os.RemoveAll(backupDir)
	}

	return true
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// scaffoldDir returns the path to the scaffold to use (cached or embedded).
// Returns the embedded "_scaffold" marker if no cache is available.
func scaffoldDir() string {
	cacheDir := scaffoldCache()
	if cacheDir == "" {
		return ""
	}
	candidate := filepath.Join(cacheDir, "_scaffold")
	if dirExists(candidate) {
		return candidate
	}
	return ""
}
