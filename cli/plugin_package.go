package cli

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	plugincontract "lemmego.org/plugin"
)

var pluginPackage = &cobra.Command{
	Use:   "package <plugin-directory>",
	Short: "Create a clean source archive for marketplace validation",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if !isLemmegoProject() {
			return errors.New("this does not appear to be a Lemmego project directory")
		}
		output, _ := cmd.Flags().GetString("output")
		force, _ := cmd.Flags().GetBool("force")
		archivePath, digest, err := packagePlugin(args[0], output, force)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Created %s\nSHA-256: %s\n", archivePath, digest)
		return err
	},
}

func init() {
	pluginPackage.Flags().String("output", "", "Output archive path (default: .lemmego/plugin-artifacts/<plugin-id>.zip)")
	pluginPackage.Flags().Bool("force", false, "Replace an existing output archive")
}

func packagePlugin(pluginDir, requestedOutput string, force bool) (string, string, error) {
	pluginPath, err := filepath.Abs(pluginDir)
	if err != nil {
		return "", "", err
	}
	pluginPath, err = filepath.EvalSymlinks(pluginPath)
	if err != nil {
		return "", "", err
	}
	manifest, err := readPluginManifest(pluginPath)
	if err != nil {
		return "", "", err
	}
	if err = validatePluginManifest(manifest); err != nil {
		return "", "", err
	}
	modulePath, err := readGoModulePath(pluginPath)
	if err != nil {
		return "", "", err
	}
	if err = manifest.ValidateModule(modulePath); err != nil {
		return "", "", err
	}
	if err = checkFrameworkCompatibility(manifest); err != nil {
		return "", "", err
	}

	repository, err := gitOutput(pluginPath, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", fmt.Errorf("plugin source must be inside a Git repository: %w", err)
	}
	repository = strings.TrimSpace(repository)
	repository, err = filepath.EvalSymlinks(repository)
	if err != nil {
		return "", "", fmt.Errorf("resolving plugin Git repository: %w", err)
	}
	relativePlugin, err := filepath.Rel(repository, pluginPath)
	if err != nil || relativePlugin == ".." || strings.HasPrefix(relativePlugin, ".."+string(filepath.Separator)) || filepath.IsAbs(relativePlugin) {
		return "", "", errors.New("plugin directory is outside its Git repository")
	}
	if relativePlugin == "." {
		relativePlugin = ""
	}
	statusArgs := []string{"status", "--porcelain", "--untracked-files=all", "--"}
	if relativePlugin != "" {
		statusArgs = append(statusArgs, relativePlugin)
	}
	status, err := gitOutput(repository, statusArgs...)
	if err != nil {
		return "", "", fmt.Errorf("checking plugin source state: %w", err)
	}
	if strings.TrimSpace(status) != "" {
		return "", "", errors.New("plugin source has uncommitted or untracked changes; commit them before packaging")
	}

	filesArgs := []string{"ls-files", "-z", "--"}
	if relativePlugin != "" {
		filesArgs = append(filesArgs, relativePlugin)
	} else {
		filesArgs = append(filesArgs, ".")
	}
	output, err := gitOutput(repository, filesArgs...)
	if err != nil {
		return "", "", fmt.Errorf("listing tracked plugin files: %w", err)
	}
	files, err := pluginArchiveFiles(repository, pluginPath, relativePlugin, output)
	if err != nil {
		return "", "", err
	}
	if len(files) == 0 || len(files) > plugincontract.MaxSourceArchiveFiles {
		return "", "", fmt.Errorf("plugin archive must contain between 1 and %d tracked files", plugincontract.MaxSourceArchiveFiles)
	}
	if !containsPluginArchiveFile(files, "lemmego.plugin.json") || !containsPluginArchiveFile(files, "go.mod") {
		return "", "", errors.New("plugin source must track root-level lemmego.plugin.json and go.mod files")
	}

	var expanded uint64
	for _, file := range files {
		if file.size < 0 {
			return "", "", fmt.Errorf("plugin file %q has an invalid size", file.name)
		}
		if uint64(file.size) > plugincontract.MaxSourceExpandedBytes-expanded {
			return "", "", fmt.Errorf("plugin source expands beyond the %d byte limit", plugincontract.MaxSourceExpandedBytes)
		}
		expanded += uint64(file.size)
	}

	archivePath, err := pluginArchiveOutputPath(requestedOutput, manifest.ID)
	if err != nil {
		return "", "", err
	}
	if inside, _ := pathWithin(pluginPath, archivePath); inside {
		return "", "", errors.New("archive output must be outside the plugin source directory")
	}
	if _, err = os.Lstat(archivePath); err == nil && !force {
		return "", "", fmt.Errorf("archive %s already exists; pass --force to replace it", archivePath)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}
	if err = os.MkdirAll(filepath.Dir(archivePath), 0o755); err != nil {
		return "", "", err
	}
	temporary, err := os.CreateTemp(filepath.Dir(archivePath), ".plugin-archive-*.zip")
	if err != nil {
		return "", "", err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err = writePluginArchive(temporary, files); err != nil {
		_ = temporary.Close()
		return "", "", err
	}
	if err = temporary.Sync(); err != nil {
		_ = temporary.Close()
		return "", "", err
	}
	if err = temporary.Close(); err != nil {
		return "", "", err
	}
	info, err := os.Stat(temporaryPath)
	if err != nil {
		return "", "", err
	}
	if info.Size() > plugincontract.MaxSourceArchiveBytes {
		return "", "", fmt.Errorf("plugin archive exceeds the %d byte limit", plugincontract.MaxSourceArchiveBytes)
	}
	digest, err := fileSHA256(temporaryPath)
	if err != nil {
		return "", "", err
	}
	if err = os.Rename(temporaryPath, archivePath); err != nil {
		return "", "", err
	}
	absoluteOutput, err := filepath.Abs(archivePath)
	return absoluteOutput, digest, err
}

type pluginArchiveFile struct {
	name string
	path string
	size int64
	mode os.FileMode
}

func pluginArchiveFiles(repository, pluginPath, relativePlugin, output string) ([]pluginArchiveFile, error) {
	if output == "" {
		return nil, errors.New("plugin repository contains no tracked files")
	}
	names := strings.Split(output, "\x00")
	files := make([]pluginArchiveFile, 0, len(names))
	for _, repositoryName := range names {
		if repositoryName == "" {
			continue
		}
		name := repositoryName
		if relativePlugin != "" {
			prefix := filepath.ToSlash(relativePlugin) + "/"
			name = strings.TrimPrefix(name, prefix)
			if name == repositoryName {
				continue
			}
		}
		name = filepath.ToSlash(name)
		if err := validatePluginArchiveFileName(name); err != nil {
			return nil, err
		}
		if sensitivePluginArchiveFile(name) {
			return nil, fmt.Errorf("plugin source contains a sensitive file path %q", name)
		}
		fullPath := filepath.Join(repository, filepath.FromSlash(repositoryName))
		info, err := os.Lstat(fullPath)
		if err != nil {
			return nil, fmt.Errorf("reading tracked plugin file %q: %w", name, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("plugin source contains unsupported file type at %q", name)
		}
		resolved, err := filepath.EvalSymlinks(fullPath)
		if err != nil || resolved != fullPath {
			return nil, fmt.Errorf("plugin source contains a symbolic link at %q", name)
		}
		files = append(files, pluginArchiveFile{name: name, path: fullPath, size: info.Size(), mode: info.Mode()})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
	return files, nil
}

func validatePluginArchiveFileName(name string) error {
	if name == "" || strings.ContainsRune(name, '\\') || strings.HasPrefix(name, "/") {
		return fmt.Errorf("plugin source contains an invalid path %q", name)
	}
	cleaned := path.Clean(name)
	if cleaned != name || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return fmt.Errorf("plugin source contains an unsafe path %q", name)
	}
	return nil
}

func sensitivePluginArchiveFile(name string) bool {
	base := strings.ToLower(filepath.Base(name))
	if base == ".env" || strings.HasPrefix(base, ".env.") && base != ".env.example" {
		return true
	}
	switch filepath.Ext(base) {
	case ".pem", ".key", ".p12", ".pfx":
		return true
	default:
		return false
	}
}

func containsPluginArchiveFile(files []pluginArchiveFile, name string) bool {
	for _, file := range files {
		if file.name == name {
			return true
		}
	}
	return false
}

func pluginArchiveOutputPath(requested, pluginID string) (string, error) {
	if requested == "" {
		requested = filepath.Join(".lemmego", "plugin-artifacts", pluginID+".zip")
	}
	return filepath.Abs(requested)
}

func pathWithin(parent, child string) (bool, error) {
	relative, err := filepath.Rel(parent, child)
	if err != nil {
		return false, err
	}
	return relative == "." || relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)), nil
}

func gitOutput(directory string, args ...string) (string, error) {
	command := exec.Command("git", args...)
	command.Dir = directory
	output, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(output), nil
}

func writePluginArchive(destination io.Writer, files []pluginArchiveFile) error {
	archive := zip.NewWriter(destination)
	for _, file := range files {
		header := &zip.FileHeader{Name: file.name, Method: zip.Deflate}
		header.SetMode(file.mode.Perm())
		header.Modified = time.Date(1980, time.January, 1, 0, 0, 0, 0, time.UTC)
		writer, err := archive.CreateHeader(header)
		if err != nil {
			_ = archive.Close()
			return err
		}
		source, err := os.Open(file.path)
		if err != nil {
			_ = archive.Close()
			return fmt.Errorf("opening plugin source %q: %w", file.name, err)
		}
		written, copyErr := io.Copy(writer, io.LimitReader(source, file.size+1))
		closeErr := source.Close()
		if copyErr != nil || closeErr != nil {
			_ = archive.Close()
			return errors.Join(copyErr, closeErr)
		}
		if written != file.size {
			_ = archive.Close()
			return fmt.Errorf("plugin source %q changed while packaging", file.name)
		}
	}
	return archive.Close()
}

func fileSHA256(name string) (string, error) {
	file, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
