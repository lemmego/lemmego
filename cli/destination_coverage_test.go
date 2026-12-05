package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureEmptyProjectDestinationValidation(t *testing.T) {
	root := t.TempDir()
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(original); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	})

	if err := ensureEmptyDir("new-project"); err != nil {
		t.Fatalf("new destination: %v", err)
	}
	if info, err := os.Stat(filepath.Join(root, "new-project")); err != nil || !info.IsDir() {
		t.Fatalf("new destination stat = %v, %v", info, err)
	}
	if err := ensureEmptyDir("new-project"); err != nil {
		t.Fatalf("existing empty destination: %v", err)
	}

	if err := os.Mkdir("occupied", 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("occupied", "keep.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ensureEmptyDir("occupied"); err == nil {
		t.Fatal("destination with existing content should be rejected")
	}
	if err := ensureEmptyDir(""); err == nil {
		t.Fatal("empty destination should be rejected")
	}
	if err := ensureEmptyDir("../outside"); err == nil {
		t.Fatal("destination traversal should be rejected")
	}
	if err := ensureEmptyDir(root); err == nil {
		t.Fatal("absolute destination should be rejected")
	}

	if err := os.Symlink(filepath.Join(root, "new-project"), "linked"); err != nil {
		t.Fatal(err)
	}
	if err := ensureEmptyDir("linked/child"); err == nil {
		t.Fatal("destination through a symlink should be rejected")
	}
	if err := os.WriteFile("not-a-directory", []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ensureEmptyDir("not-a-directory"); err == nil {
		t.Fatal("file destination should be rejected")
	}
}

func TestSQLDriverNeedsURLOnlyForLibSQL(t *testing.T) {
	if !SQLLibSQL.NeedsURL() {
		t.Fatal("libSQL should use a URL")
	}
	for _, driver := range []SQLDriver{SQLNone, SQLSQLite, SQLMySQL, SQLPostgres} {
		if driver.NeedsURL() {
			t.Errorf("%s should use host and port, not URL", driver)
		}
	}
}
