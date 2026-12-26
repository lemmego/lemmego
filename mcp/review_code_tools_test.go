package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewCodeFindsLayerAndHandlerViolations(t *testing.T) {
	root := t.TempDir()
	write := func(rel, source string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("internal/handlers/update_client_report_status.go", `package handlers

func UpdateClientReportStatusHandler() error {
	return nil
}
`)
	write("internal/handlers/mixed_handlers.go", `package handlers

func PostIndexHandler() error { return nil }
func PostExportInvokeHandler() error { return nil }
func helper() {}
`)
	write("internal/models/post.go", "package models\n\nfunc (p Post) TooLong() {\n"+strings.Repeat("\t_ = 1\n", 40)+"}\n")
	write("internal/handlers/scratch.txt", "temporary")
	write("internal/custom/package.go", "package custom")

	_, out, err := (&Server{}).reviewCode(context.Background(), nil, reviewCodeInput{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	rules := map[string]bool{}
	for _, finding := range out.Findings {
		rules[finding.Rule] = true
	}
	for _, rule := range []string{"layer-file-name", "handler-kind", "handler-method", "function-length", "layer-file", "internal-directory"} {
		if !rules[rule] {
			t.Errorf("missing %s finding: %+v", rule, out.Findings)
		}
	}
}

func TestReviewCodeAcceptsResourcefulAndSingleInvokeFiles(t *testing.T) {
	root := t.TempDir()
	for rel, source := range map[string]string{
		"internal/handlers/post_handlers.go": `package handlers
func PostIndexHandler() error { return nil }
func PostStoreHandler() error { return nil }
`,
		"internal/handlers/post_export_handler.go": `package handlers
func PostExportInvokeHandler() error { return nil }
`,
		"internal/models/post.go": "package models\ntype Post struct{}\n",
	} {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, out, err := (&Server{}).reviewCode(context.Background(), nil, reviewCodeInput{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Findings) != 0 {
		t.Fatalf("valid conventions produced findings: %+v", out.Findings)
	}
}

func TestReviewCodeAcceptsNestedHandlerServiceAndInputPackages(t *testing.T) {
	root := t.TempDir()
	for rel, source := range map[string]string{
		"internal/handlers/admin/accounts/post_handlers.go": `package accounts
func PostIndexHandler() error { return nil }
`,
		"internal/services/billing/reports/invoice_service.go": `package reports
type InvoiceService struct{}
`,
		"internal/inputs/admin/accounts/create_input.go": `package accounts
type CreateInput struct{}
`,
	} {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, out, err := (&Server{}).reviewCode(context.Background(), nil, reviewCodeInput{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Findings) != 0 {
		t.Fatalf("valid nested packages produced findings: %+v", out.Findings)
	}
}

func TestReviewCodeFlagsNestedPackageClauseMismatchAndInvalidDirectory(t *testing.T) {
	root := t.TempDir()
	for rel, source := range map[string]string{
		"internal/inputs/admin/accounts/create_input.go": "package wrong\ntype CreateInput struct{}\n",
		"internal/inputs/admin/type/bad_input.go":        "package type\ntype BadInput struct{}\n",
		"internal/inputs/admin/bad_name/bad_input.go":    "package bad_name\ntype BadInput struct{}\n",
	} {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, out, err := (&Server{}).reviewCode(context.Background(), nil, reviewCodeInput{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	rules := map[string]bool{}
	for _, finding := range out.Findings {
		rules[finding.Rule] = true
	}
	if !rules["resource-package"] || !rules["resource-directory-name"] {
		t.Fatalf("expected nested package findings, got %+v", out.Findings)
	}
}

// internal/dto is a standard layer: a package per resource, files named for
// what they describe, and the package clause checked as for handlers.
func TestReviewCodeAcceptsADTOLayerWithResourcePackages(t *testing.T) {
	root := t.TempDir()
	write := func(rel, source string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("internal/dto/helpcenter/api.go", "package helpcenter\n\ntype Index struct {\n\tTitle string `json:\"title\"`\n}\n")
	write("internal/dto/search/search.go", "package search\n\ntype Response struct{}\n")
	_, out, err := (&Server{}).reviewCode(context.Background(), nil, reviewCodeInput{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Findings) != 0 {
		t.Fatalf("a dto layer produced findings: %+v", out.Findings)
	}

	write("internal/dto/articles/article.go", "package wrong\n\ntype Article struct{}\n")
	write("internal/dto/help_center/topic.go", "package help_center\n\ntype Topic struct{}\n")
	_, out, err = (&Server{}).reviewCode(context.Background(), nil, reviewCodeInput{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	rules := map[string]bool{}
	for _, finding := range out.Findings {
		rules[finding.Rule] = true
	}
	if !rules["resource-package"] || !rules["resource-directory-name"] || rules["internal-directory"] {
		t.Fatalf("want the package checks on dto and no custom-directory finding, got %+v", out.Findings)
	}
}

func TestReviewCodeFunctionLengthAllowsFortyLines(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "services")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A function of n lines: the signature, n-2 statements and the closing brace.
	fn := func(name string, n int) string {
		return "func " + name + "() {\n" + strings.Repeat("\t_ = 1\n", n-2) + "}\n"
	}
	src := "package services\n\n" + fn("Forty", 40) + "\n" + fn("FortyOne", 41)
	if err := os.WriteFile(filepath.Join(dir, "report_service.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	_, out, err := (&Server{}).reviewCode(context.Background(), nil, reviewCodeInput{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	var flagged []string
	for _, finding := range out.Findings {
		if finding.Rule == "function-length" {
			flagged = append(flagged, finding.Message)
		}
	}
	if len(flagged) != 1 || !strings.HasPrefix(flagged[0], "FortyOne is 41 lines") {
		t.Fatalf("function-length findings = %q, want only FortyOne (41 lines)", flagged)
	}
}
