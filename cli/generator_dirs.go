package cli

import (
	"bytes"
	"context"
	"fmt"
	"go/token"
	"os"
	"path/filepath"
	"strings"

	"lemmego.org/fsys"
)

// generatedFiles writes generated source below the working directory — the
// project — through the local disk driver, which refuses a path that leaves
// it and writes each file whole or not at all.
type generatedFiles struct{ disk *fsys.LocalStorage }

func newGeneratedFiles() generatedFiles { return generatedFiles{disk: fsys.NewLocalStorage("")} }

// Write stores one generated file, creating its directory.
func (g generatedFiles) Write(path string, contents []byte) error {
	return g.disk.Write(context.Background(), filepath.ToSlash(filepath.Clean(path)), bytes.NewReader(contents))
}

// ensurePackageDir creates the directory a generated file goes into.
//
// A project says where its code lives, so the target can be somewhere that
// does not exist yet: somebody moving their handlers to ./app/http/handlers
// should not have to create the directory by hand, and without this the write
// fails with a bare "no such file or directory".
func ensurePackageDir(files generatedFiles, path string) error {
	if path == "" {
		return fmt.Errorf("no output directory was resolved")
	}
	if err := os.MkdirAll(filepath.Join(files.disk.RootDirectory, path), 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", path, err)
	}
	return nil
}

// packageDirectory resolves a generator's --dir below its configured base.
// Each directory is a Go package, and the generated package uses the final
// segment. Rejecting non-canonical paths keeps output within the configured
// resource directory.
func packageDirectory(base, dir string) (string, string, error) {
	base = filepath.Clean(base)
	if base == "." || base == "" {
		return "", "", fmt.Errorf("no output directory was resolved")
	}
	if strings.TrimSpace(dir) == "" {
		return base, filepath.Base(base), nil
	}
	if strings.Contains(dir, `\`) || filepath.IsAbs(dir) || filepath.VolumeName(dir) != "" {
		return "", "", fmt.Errorf("--dir %q must be a relative slash-separated path", dir)
	}
	if filepath.ToSlash(filepath.Clean(dir)) != dir || dir == "." || dir == ".." || strings.HasPrefix(dir, "../") {
		return "", "", fmt.Errorf("--dir %q must be a clean relative path below the configured directory", dir)
	}
	segments := strings.Split(dir, "/")
	for _, segment := range segments {
		if !validPackageSegment(segment) {
			return "", "", fmt.Errorf("--dir segment %q must be a lowercase Go package name using letters and digits", segment)
		}
	}
	return filepath.Join(base, filepath.FromSlash(dir)), segments[len(segments)-1], nil
}

func validPackageSegment(segment string) bool {
	if segment == "" || !token.IsIdentifier(segment) || token.Lookup(segment).IsKeyword() {
		return false
	}
	for index, char := range segment {
		if (char < 'a' || char > 'z') && (char < '0' || char > '9' || index == 0) {
			return false
		}
	}
	return true
}
