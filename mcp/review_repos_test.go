package mcp

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func writeReviewTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, source := range files {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestReviewCodeAcceptsNestedRepositoryPackages: a repository package per
// resource — internal/repos/feedback/ — is a resource folder like
// internal/services/billing/, held to the same package-name rules; it was
// reported as a nested-layer-directory.
func TestReviewCodeAcceptsNestedRepositoryPackages(t *testing.T) {
	root := t.TempDir()
	writeReviewTree(t, root, map[string]string{
		"internal/repos/feedback/feedback_repo.go":                   "package feedback\ntype Repository struct{}\n",
		"internal/repos/helpcenter/articles/article_repo.go":         "package articles\ntype Repository struct{}\n",
		"internal/repositories/feedback/feedback_repository.go":      "package feedback\ntype Repository struct{}\n",
		"internal/repos/post_repo.go":                                "package repos\n",
		"internal/repositories/legacy_repository.go":                 "package repositories\n",
		"internal/repositories/feedback/feedback_repository_test.go": "package feedback\n",
	})
	_, out, err := (&Server{}).reviewCode(context.Background(), nil, reviewCodeInput{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Findings) != 0 {
		t.Fatalf("nested repository packages produced findings: %+v", out.Findings)
	}

	bad := t.TempDir()
	writeReviewTree(t, bad, map[string]string{
		"internal/repos/feedback/feedback_repo.go":         "package repos\n",
		"internal/repos/help_center/article_repo.go":       "package help_center\n",
		"internal/repositories/type/thing_repository.go":   "package type\n",
		"internal/repositories/feedback/feedback_store.go": "package feedback\n",
	})
	_, out, err = (&Server{}).reviewCode(context.Background(), nil, reviewCodeInput{Root: bad})
	if err != nil {
		t.Fatal(err)
	}
	rules := map[string]int{}
	for _, finding := range out.Findings {
		rules[finding.Rule]++
	}
	if rules["resource-package"] != 1 || rules["resource-directory-name"] != 2 || rules["layer-file-name"] != 1 || rules["nested-layer-directory"] != 0 {
		t.Fatalf("findings = %+v; want the package clause, both directory names and the file name", out.Findings)
	}
}
