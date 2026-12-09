package cli

import (
	"fmt"
	"go/token"
	"path/filepath"
	"strings"

	"lemmego.org/fsys"
)

// ensurePackageDir creates the directory a generated file goes into.
//
// A project says where its code lives, so the target can be somewhere that
// does not exist yet: somebody moving their handlers to ./app/http/handlers
// should not have to create the directory by hand, and without this the write
// fails with a bare "no such file or directory".
func ensurePackageDir(fs fsys.FS, path string) error {
	if path == "" {
		return fmt.Errorf("no output directory was resolved")
	}
	if exists, _ := fs.Exists(path); exists {
		return nil
	}
	if err := fs.CreateDirectory(path); err != nil {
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
