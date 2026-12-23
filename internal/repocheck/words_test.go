package repocheck

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// unwanted are words no file in the repository may contain, in any case.
// Each is spelt in pieces so that this file does not contain it.
//
// The framework explains its designs on their own terms: a comment states the
// behaviour, the convention or the bug it avoids, rather than which other
// framework does what. A sentence that leans on another framework's name is
// opaque to a reader who does not know it, and it goes stale when that
// framework changes.
var unwanted = []string{
	"lara" + "vel",
}

// TestNoFileMentionsAnUnwantedWord scans every file git tracks, and every file
// it would track once added, by name and by content. Ignored files are not
// scanned: they are build output and local state, not something shipped.
func TestNoFileMentionsAnUnwantedWord(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("expected the module root two levels above internal/repocheck: %v", err)
	}

	files, err := gitFiles(root)
	if err != nil {
		// Not a git checkout — the module as downloaded by a consumer. Every
		// file it holds is one that was shipped, so all of them are scanned.
		files, err = walkFiles(root)
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(files) == 0 {
		t.Fatal("found no files to scan")
	}

	for _, rel := range files {
		for _, word := range unwanted {
			if strings.Contains(strings.ToLower(rel), word) {
				t.Errorf("%s: the file name contains %q", rel, word)
			}
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if errors.Is(err, fs.ErrNotExist) {
			continue // tracked, deleted in the working tree
		}
		if err != nil {
			t.Fatal(err)
		}
		lower := bytes.ToLower(data)
		for _, word := range unwanted {
			if !bytes.Contains(lower, []byte(word)) {
				continue
			}
			for i, line := range bytes.Split(lower, []byte("\n")) {
				if bytes.Contains(line, []byte(word)) {
					t.Errorf("%s:%d contains %q", rel, i+1, word)
				}
			}
		}
	}
}

// gitFiles lists the files git tracks plus the untracked ones it does not
// ignore, relative to root, with forward slashes.
func gitFiles(root string) ([]string, error) {
	cmd := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

func walkFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	return files, err
}
