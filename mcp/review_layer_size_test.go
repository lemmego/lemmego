package mcp

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// TestReviewCodeWarnsAboutALargeLayerPackage: a repository package of 240
// files recompiled whole, with its hundred importers, after every edit.
// review-code warns about a layer package past the thresholds — as a
// warning, apart from the findings, so a caller that fails on any finding
// is not failed by it — and names the packages that import it.
func TestReviewCodeWarnsAboutALargeLayerPackage(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{"go.mod": "module example.test/app\n\ngo 1.27\n"}
	for i := range maxLayerPackageFiles + 1 {
		files[fmt.Sprintf("internal/repos/thing%d_repo.go", i)] = "package repos\n"
		files[fmt.Sprintf("internal/models/thing%d.go", i)] = "package models\n"
	}
	files["internal/repos/thing0_repo_test.go"] = "package repos\n"
	files["internal/services/big_service.go"] = "package services\n" + strings.Repeat("\n", maxLayerPackageLines)
	for _, importer := range []string{"internal/handlers/a_handlers.go", "internal/handlers/b_handlers.go", "internal/services/billing/billing_service.go"} {
		pkg := importer[strings.LastIndex(importer[:strings.LastIndex(importer, "/")], "/")+1 : strings.LastIndex(importer, "/")]
		files[importer] = "package " + pkg + "\nimport _ \"example.test/app/internal/repos\"\n"
	}
	files["internal/handlers/c_handlers_test.go"] = "package handlers\nimport _ \"example.test/app/internal/services\"\n"
	writeReviewTree(t, root, files)

	_, out, err := (&Server{}).reviewCode(context.Background(), nil, reviewCodeInput{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	for _, finding := range out.Findings {
		if finding.Rule == "large-layer-package" {
			t.Fatalf("a large package is a finding, which fails callers; want a warning: %+v", finding)
		}
	}
	warned := map[string]string{}
	for _, warning := range out.Warnings {
		if warning.Rule == "large-layer-package" {
			warned[warning.Path] = warning.Message
		}
	}
	repos := warned["internal/repos"]
	if !strings.Contains(repos, "one package of 51 files") || !strings.Contains(repos, "the 2 packages that import it") ||
		!strings.Contains(repos, "internal/repos/<resource>/") {
		t.Fatalf("internal/repos warning = %q; want 51 files, 2 importers and the split", repos)
	}
	if services := warned["internal/services"]; !strings.Contains(services, "(10001 lines)") || !strings.Contains(services, "the 0 packages") {
		t.Fatalf("internal/services warning = %q; want its 10001 lines and no importer (a test's import is not one)", services)
	}
	if _, ok := warned["internal/models"]; ok || len(warned) != 2 {
		t.Fatalf("warnings = %v; models are never warned about, nor anything else here", warned)
	}
}
