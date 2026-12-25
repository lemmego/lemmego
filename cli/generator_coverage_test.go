package cli

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func chdirForTest(t *testing.T, dir string) {
	t.Helper()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(previous) })
}

func readGeneratedFile(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if strings.Contains(text, "<no value>") || strings.Contains(text, "{{") {
		t.Fatalf("generated file contains an unresolved template: %s", text)
	}
	return text
}

func assertGoSource(t *testing.T, path string) string {
	t.Helper()
	text := readGeneratedFile(t, path)
	if _, err := parser.ParseFile(token.NewFileSet(), path, text, parser.AllErrors); err != nil {
		t.Fatalf("generated Go source does not parse: %v\n%s", err, text)
	}
	return text
}

func TestGeneratorsWriteConfiguredPaths(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	seedPaths(t, projectPaths{
		HandlerPath:   "generated/handlers",
		InputPath:     "generated/inputs",
		ModelPath:     "generated/models",
		CommandPath:   "generated/commands",
		ServicePath:   "generated/services",
		MigrationPath: "generated/migrations",
	})

	if err := NewHandlerGenerator(&HandlerConfig{Name: "user"}).Generate([]byte("// handler append\n")); err != nil {
		t.Fatal(err)
	}
	if got := assertGoSource(t, "generated/handlers/user_handlers.go"); !strings.Contains(got, "UserIndexHandler") || !strings.Contains(got, "handler append") {
		t.Fatalf("handler output missing expected content: %s", got)
	}
	if err := NewHandlerGenerator(&HandlerConfig{Name: "user", Dir: "admin/accounts"}).Generate(); err != nil {
		t.Fatal(err)
	}
	if got := assertGoSource(t, "generated/handlers/admin/accounts/user_handlers.go"); !strings.HasPrefix(got, "package accounts") {
		t.Fatalf("nested handler package name mismatch: %s", got)
	}
	if err := NewInvokeHandlerGenerator(&InvokeHandlerConfig{Name: "post_export"}).Generate(); err != nil {
		t.Fatal(err)
	}
	if got := assertGoSource(t, "generated/handlers/post_export_handler.go"); !strings.Contains(got, "PostExportInvokeHandler") || strings.Count(got, "func ") != 1 {
		t.Fatalf("invokable handler must contain one InvokeHandler: %s", got)
	}

	if err := NewModelGenerator(&ModelConfig{Name: "user", Fields: []*ModelField{
		{Name: "id", Type: "uint64", Primary: true},
		{Name: "display_name", Type: "string", Required: true},
	}}).Generate(); err != nil {
		t.Fatal(err)
	}
	if got := assertGoSource(t, "generated/models/user.go"); !strings.Contains(got, "DisplayName string") {
		t.Fatalf("model output missing field: %s", got)
	}

	if err := NewInputGenerator(&InputConfig{Name: "user", Fields: []*InputField{
		{Name: "email", Type: "string", Required: true, Unique: true, Table: "users"},
		{Name: "avatar", Type: "file"},
	}}).Generate(); err != nil {
		t.Fatal(err)
	}
	if got := assertGoSource(t, "generated/inputs/user_input.go"); !strings.Contains(got, "multipart.FileHeader") || !strings.Contains(got, "db") {
		t.Fatalf("input output missing conditional imports: %s", got)
	}
	if err := NewInputGenerator(&InputConfig{Name: "create_user", Dir: "users/admin"}).Generate(); err != nil {
		t.Fatal(err)
	}
	if got := assertGoSource(t, "generated/inputs/users/admin/create_user_input.go"); !strings.HasPrefix(got, "package admin") {
		t.Fatalf("nested input package name mismatch: %s", got)
	}

	if err := NewMigrationGenerator(&MigrationConfig{
		TableName:      "users",
		Fields:         []*MigrationField{{Name: "email", Type: "string", Unique: true}, {Name: "team_id", Type: "unsignedBigInt", ForeignConstrained: true}},
		PrimaryColumns: []string{"email"},
		UniqueColumns:  [][]string{{"email"}},
		ForeignColumns: [][]string{{"team_id"}},
		Timestamps:     true,
	}).BumpVersion().Generate([]byte("// migration append\n")); err != nil {
		t.Fatal(err)
	}
	matches, err := filepath.Glob("generated/migrations/*.go")
	if err != nil || len(matches) != 1 {
		t.Fatalf("expected one generated migration, got %v: %v", matches, err)
	}
	generated := assertGoSource(t, matches[0])
	for _, want := range []string{
		`var _ = migration.Add("`, `_create_users_table",`,
		`t.String("email", 255).Unique()`, `t.ForeignID("team_id").Constrained()`,
		`t.Foreign("team_id").Constrained()`, "t.Timestamps()", "t.SoftDeletes()",
		`migration.Drop("users"),`, "// migration append",
	} {
		if !strings.Contains(generated, want) {
			t.Errorf("the generated migration lacks %q:\n%s", want, generated)
		}
	}
	if strings.Contains(generated, "AddMigration") || strings.Contains(generated, `"created_at"`) {
		t.Errorf("the generated migration is in the old shape:\n%s", generated)
	}
	if strings.Contains(generated, "t.ID()") {
		t.Errorf("a table with a primary key of its own was given t.ID() as well:\n%s", generated)
	}
}

func TestAIAgentGeneratorWritesAConfiguredAgent(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	seedPaths(t, projectPaths{AIAgentPath: "domain/ai/agents"})
	if err := NewAIAgentGenerator("incident_triage").Generate(); err != nil {
		t.Fatal(err)
	}
	got := assertGoSource(t, "domain/ai/agents/incident_triage_agent.go")
	for _, want := range []string{"IncidentTriageAgent", `return "incident_triage"`, "Instructions(context.Context)", "Model(context.Context)"} {
		if !strings.Contains(got, want) {
			t.Errorf("generated AI agent is missing %q:\n%s", want, got)
		}
	}
}

func TestAIAgentGeneratorNestedPathAndCommand(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	seedPaths(t, projectPaths{AIAgentPath: "internal/ai/agents"})
	generator := NewAIAgentGenerator("incident_triage", "support/triage")
	if got := generator.GetPackagePath(); got != filepath.Join("internal/ai/agents", "support/triage") {
		t.Fatalf("GetPackagePath() = %q", got)
	}
	if err := generator.Generate(); err != nil {
		t.Fatal(err)
	}
	if got := assertGoSource(t, "internal/ai/agents/support/triage/incident_triage_agent.go"); !strings.HasPrefix(got, "package triage") {
		t.Fatalf("nested agent has wrong package: %s", got)
	}
	if got := NewAIAgentGenerator("incident_triage", "../outside").GetPackagePath(); got != "" {
		t.Fatalf("GetPackagePath() for an unsafe directory = %q, want empty", got)
	}
	if err := NewAIAgentGenerator("incident_triage", "../outside").Generate(); err == nil {
		t.Fatal("AI agent generator accepted a path traversal")
	}
	previousDir, _ := aiAgentCmd.Flags().GetString("dir")
	t.Cleanup(func() { _ = aiAgentCmd.Flags().Set("dir", previousDir) })
	if err := aiAgentCmd.Flags().Set("dir", "support/commands"); err != nil {
		t.Fatal(err)
	}
	if err := aiAgentCmd.RunE(aiAgentCmd, []string{"workspace_helper"}); err != nil {
		t.Fatal(err)
	}
}

func TestCommandAndServiceGeneratorsWriteConfiguredNestedPackages(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	seedPaths(t, projectPaths{CommandPath: "domain/commands", ServicePath: "domain/services"})

	if err := NewCommandGenerator("sync_records", "admin").Generate(); err != nil {
		t.Fatal(err)
	}
	if got := assertGoSource(t, "domain/commands/admin/sync_records.go"); !strings.Contains(got, "var SyncRecordsCommand app.Command") {
		t.Fatalf("command stub missing expected factory: %s", got)
	}
	if err := NewServiceGenerator("publish_invoice", "billing/reports").Generate(); err != nil {
		t.Fatal(err)
	}
	if got := assertGoSource(t, "domain/services/billing/reports/publish_invoice_service.go"); !strings.HasPrefix(got, "package reports") || !strings.Contains(got, "type PublishInvoiceService struct") {
		t.Fatalf("service stub missing expected package/type: %s", got)
	}
}

func TestCommandGeneratorCommandAndValidationPaths(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	seedPaths(t, projectPaths{CommandPath: "internal/commands"})
	previousDir, _ := commandCmd.Flags().GetString("dir")
	t.Cleanup(func() { _ = commandCmd.Flags().Set("dir", previousDir) })
	if err := commandCmd.Flags().Set("dir", "admin"); err != nil {
		t.Fatal(err)
	}
	if err := commandCmd.RunE(commandCmd, []string{"sync_records"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("internal/commands/admin/sync_records.go"); err != nil {
		t.Fatalf("command CLI did not write its nested output: %v", err)
	}
	if err := commandCmd.RunE(commandCmd, []string{"not-valid"}); err == nil {
		t.Fatal("command CLI accepted an invalid name")
	}
	if err := NewCommandGenerator("valid_name", "../outside").Generate(); err == nil {
		t.Fatal("command generator accepted a path traversal")
	}
	previousStub := commandStub
	commandStub = "{{.missing}}"
	t.Cleanup(func() { commandStub = previousStub })
	if err := NewCommandGenerator("valid_name", "").Generate(); err == nil {
		t.Fatal("command generator ignored a template execution error")
	}
}

func TestServiceGeneratorCommandAndValidationPaths(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	seedPaths(t, projectPaths{ServicePath: "internal/services"})
	previousDir, _ := serviceCmd.Flags().GetString("dir")
	t.Cleanup(func() { _ = serviceCmd.Flags().Set("dir", previousDir) })
	if err := serviceCmd.Flags().Set("dir", "billing"); err != nil {
		t.Fatal(err)
	}
	if err := serviceCmd.RunE(serviceCmd, []string{"publish_invoice"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("internal/services/billing/publish_invoice_service.go"); err != nil {
		t.Fatalf("service CLI did not write its nested output: %v", err)
	}
	if err := serviceCmd.RunE(serviceCmd, []string{"not-valid"}); err == nil {
		t.Fatal("service CLI accepted an invalid name")
	}
	if err := NewServiceGenerator("valid_name", "../outside").Generate(); err == nil {
		t.Fatal("service generator accepted a path traversal")
	}
	previousStub := serviceStub
	serviceStub = "{{.missing}}"
	t.Cleanup(func() { serviceStub = previousStub })
	if err := NewServiceGenerator("valid_name", "").Generate(); err == nil {
		t.Fatal("service generator ignored a template execution error")
	}
}

func TestCodeGeneratorsRejectInvalidDirectoriesAndDirectoryCreationErrors(t *testing.T) {
	seedPaths(t, conventionalPaths())
	for name, generate := range map[string]func() error{
		"handler": func() error { return NewHandlerGenerator(&HandlerConfig{Name: "valid", Dir: "../outside"}).Generate() },
		"invoke handler": func() error {
			return NewInvokeHandlerGenerator(&InvokeHandlerConfig{Name: "valid", Dir: "../outside"}).Generate()
		},
		"input": func() error { return NewInputGenerator(&InputConfig{Name: "valid", Dir: "../outside"}).Generate() },
		"model": func() error { return NewModelGenerator(&ModelConfig{Name: "valid", Dir: "../outside"}).Generate() },
	} {
		t.Run(name, func(t *testing.T) {
			if err := generate(); err == nil {
				t.Fatalf("%s generator accepted a path traversal", name)
			}
		})
	}
	root := t.TempDir()
	chdirForTest(t, root)
	if err := os.WriteFile("blocked", []byte("file blocks directory creation"), 0o644); err != nil {
		t.Fatal(err)
	}
	seedPaths(t, projectPaths{
		HandlerPath: "blocked/handlers",
		InputPath:   "blocked/inputs",
		ModelPath:   "blocked/models",
		CommandPath: "blocked/commands",
		ServicePath: "blocked/services",
		AIAgentPath: "blocked/agents",
	})
	for name, generate := range map[string]func() error{
		"handler": func() error { return NewHandlerGenerator(&HandlerConfig{Name: "invoice"}).Generate() },
		"invoke handler": func() error {
			return NewInvokeHandlerGenerator(&InvokeHandlerConfig{Name: "invoice"}).Generate()
		},
		"input":    func() error { return NewInputGenerator(&InputConfig{Name: "invoice"}).Generate() },
		"model":    func() error { return NewModelGenerator(&ModelConfig{Name: "invoice"}).Generate() },
		"command":  func() error { return NewCommandGenerator("invoice", "").Generate() },
		"service":  func() error { return NewServiceGenerator("invoice", "").Generate() },
		"AI agent": func() error { return NewAIAgentGenerator("invoice").Generate() },
	} {
		t.Run(name+" directory creation", func(t *testing.T) {
			if err := generate(); err == nil {
				t.Fatalf("%s generator ignored a directory creation failure", name)
			}
		})
	}
}

func TestGeneratorDirRejectsTraversalAndInvalidPackageSegments(t *testing.T) {
	if _, _, err := packageDirectory("", ""); err == nil {
		t.Fatal("packageDirectory accepted an empty base path")
	}
	for _, dir := range []string{"../outside", "/absolute", "valid/../outside", "valid/type", "valid/_private"} {
		if _, _, err := packageDirectory("internal/handlers", dir); err == nil {
			t.Errorf("packageDirectory(%q) accepted invalid path", dir)
		}
	}
}

func TestFormGeneratorsWriteBothFlavors(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	fields := []*FormField{
		{Name: "email", Type: "text"},
		{Name: "remember_me", Type: "boolean"},
		{Name: "role", Type: "dropdown", Choices: []string{"Admin", "Member"}},
	}

	if err := NewFormGenerator(&FormConfig{Name: "sign_in", Flavor: "react", Route: "/login", Fields: fields}).Generate(); err != nil {
		t.Fatal(err)
	}
	react := readGeneratedFile(t, "resources/js/Pages/Forms/SignIn.tsx")
	if !strings.Contains(react, "useForm<SignInFields>") || !strings.Contains(react, "remember_me") {
		t.Fatalf("React form output missing expected content: %s", react)
	}

	if err := NewFormGenerator(&FormConfig{Name: "sign_in", Flavor: "templ", Route: "/login", Fields: fields}).Generate(); err != nil {
		t.Fatal(err)
	}
	templ := readGeneratedFile(t, "templates/sign_in.templ")
	if !strings.Contains(templ, "templ SignIn") || !strings.Contains(templ, "action=\"/login\"") {
		t.Fatalf("Templ form output missing expected content: %s", templ)
	}
}

func TestFormGeneratorRejectsUnknownFlavor(t *testing.T) {
	if err := NewFormGenerator(&FormConfig{Name: "user", Flavor: "svelte"}).Generate(); err == nil {
		t.Fatal("expected unknown form flavor to fail")
	}
}

func TestGeneratorHelpers(t *testing.T) {
	if got := NewDBTagBuilder(nil, "orm").Add("primaryKey", "").Add("index", "email").Build(); got != `orm:"primaryKey,index:email"` {
		t.Fatalf("DBTagBuilder.Build() = %q", got)
	}
	if got := NewDBTagBuilder(nil, "orm").Build(); got != "" {
		t.Fatalf("empty DBTagBuilder.Build() = %q", got)
	}

	if got := guessPluralizedTableNameFromColumnName("user_id"); got != "users" {
		t.Fatalf("guessPluralizedTableNameFromColumnName() = %q", got)
	}
	if got := guessPluralizedTableNameFromColumnName("status"); got != "statuses" {
		t.Fatalf("guessPluralizedTableNameFromColumnName() = %q", got)
	}

	migration := NewMigrationGenerator(&MigrationConfig{TableName: "users", Fields: []*MigrationField{}, Timestamps: true})
	if len(migration.fields) != 0 {
		t.Fatalf("timestamp fields = %d, want none: the stub declares t.Timestamps()", len(migration.fields))
	}
	if got := migration.BumpVersion(); got != migration {
		t.Fatal("BumpVersion should return the same generator")
	}
}

func TestParseTemplateReturnsParseErrors(t *testing.T) {
	if _, err := ParseTemplate(nil, "{{", nil); err == nil {
		t.Fatal("expected malformed template to return an error")
	}
}

func TestGeneratorCommandsUseNonInteractiveArguments(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	seedPaths(t, projectPaths{
		HandlerPath:   "internal/handlers",
		InputPath:     "internal/inputs",
		ModelPath:     "internal/models",
		MigrationPath: "internal/migrations",
	})
	previousInteractive := shouldRunInteractively
	previousFlavor := flavor
	t.Cleanup(func() {
		shouldRunInteractively = previousInteractive
		flavor = previousFlavor
	})
	shouldRunInteractively = false
	flavor = "react"

	handlerCmd.Run(handlerCmd, []string{"post"})
	if err := invokeHandlerCmd.RunE(invokeHandlerCmd, []string{"post_export"}); err != nil {
		t.Fatal(err)
	}
	modelCmd.Run(modelCmd, []string{"post"})
	inputCmd.Run(inputCmd, []string{"post"})
	migrationCmd.Run(migrationCmd, []string{"posts"})
	formCmd.Run(formCmd, []string{"post_form"})
	if NewHandlerGenerator(&HandlerConfig{}).Command() == nil ||
		NewModelGenerator(&ModelConfig{}).Command() == nil ||
		NewInputGenerator(&InputConfig{}).Command() == nil ||
		NewMigrationGenerator(&MigrationConfig{}).Command() == nil {
		t.Fatal("generator returned a nil command")
	}
	handlerCmd.Run(handlerCmd, nil)
	modelCmd.Run(modelCmd, nil)
	inputCmd.Run(inputCmd, nil)
	migrationCmd.Run(migrationCmd, nil)
	formCmd.Run(formCmd, nil)

	for _, pattern := range []string{
		"internal/handlers/post_handlers.go",
		"internal/handlers/post_export_handler.go",
		"internal/models/post.go",
		"internal/inputs/post_input.go",
		"internal/migrations/*.go",
		"resources/js/Pages/Forms/PostForm.tsx",
	} {
		matches, err := filepath.Glob(pattern)
		if err != nil || len(matches) == 0 {
			t.Errorf("command did not generate %s: %v", pattern, err)
		}
	}
}
