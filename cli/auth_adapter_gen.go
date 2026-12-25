package cli

import (
	_ "embed"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"

	"github.com/iancoleman/strcase"
	"github.com/spf13/cobra"
)

var (
	//go:embed auth_adapter_gorm.txt
	authAdapterGorm string
	//go:embed auth_adapter_bun.txt
	authAdapterBun string
	//go:embed auth_adapter_gpa.txt
	authAdapterGPA string
)

// authAdapterFile is where the adapter goes, in the repos package.
const authAdapterFile = "auth_users.go"

// authAdapter is what an auth.Users adapter is written from: the model, its
// key and the columns a sign-in reads.
type authAdapter struct {
	orm           string // gorm, bun or gpa
	packageName   string
	modelImport   string
	modelPackage  string
	model         string
	keyField      string
	keyKind       string // uint, int or string
	keyBits       int
	keyColumn     string
	login         string
	passwordField string
}

// render writes the adapter's source, formatted.
func (g authAdapter) render() ([]byte, error) {
	stub := map[string]string{"gorm": authAdapterGorm, "bun": authAdapterBun, "gpa": authAdapterGPA}[g.orm]
	if stub == "" {
		return nil, fmt.Errorf("auth-adapter: --orm is gorm or bun, not %q (the Lemmego ORM needs no adapter: use ormauth.Users[T]())", g.orm)
	}
	formatKey := "user." + g.keyField
	switch g.keyKind {
	case "uint":
		formatKey = "strconv.FormatUint(uint64(user." + g.keyField + "), 10)"
	case "int":
		formatKey = "strconv.FormatInt(int64(user." + g.keyField + "), 10)"
	}
	output, err := ParseTemplate(map[string]any{
		"PackageName":   g.packageName,
		"ModelImport":   g.modelImport,
		"ModelPackage":  g.modelPackage,
		"Model":         g.model,
		"Readable":      strcase.ToDelimited(g.model, ' '),
		"KeyKind":       g.keyKind,
		"KeyBits":       g.keyBits,
		"KeyColumn":     g.keyColumn,
		"Login":         g.login,
		"PasswordField": g.passwordField,
		"FormatKey":     formatKey,
	}, stub, CommonFuncs)
	if err != nil {
		return nil, err
	}
	formatted, err := format.Source([]byte(output))
	if err != nil {
		return nil, fmt.Errorf("auth-adapter: the scaffold did not format: %w", err)
	}
	return formatted, nil
}

// scaffoldAuthAdapter is the adapter a new GORM or Bun project gets for its
// User model, the same file `lemmego gen auth-adapter` writes.
func scaffoldAuthAdapter(orm string) ([]byte, error) {
	return authAdapter{
		orm: orm, packageName: "repos",
		modelImport: "github.com/lemmego/lemmego/internal/models", modelPackage: "models",
		model: "User", keyField: "ID", keyKind: "uint", keyBits: 64, keyColumn: "id",
		login: "email", passwordField: "Password",
	}.render()
}

// AuthAdapterGenerator scaffolds an auth.Users over GORM or Bun for one model,
// reading the model's key and password fields from its source.
type AuthAdapterGenerator struct {
	ORM, Model, Login, Password string
}

func (g AuthAdapterGenerator) Generate() error {
	if g.ORM != "gorm" && g.ORM != "bun" {
		return fmt.Errorf("auth-adapter: --orm is gorm or bun, not %q (the Lemmego ORM needs no adapter: use ormauth.Users[T]())", g.ORM)
	}
	modelImportPath, modelPackage, err := modelImport()
	if err != nil {
		return err
	}
	adapter, err := describeAuthModel(Paths().ModelPath, g.Model, g.Password)
	if err != nil {
		return err
	}
	adapter.orm, adapter.modelImport, adapter.modelPackage, adapter.login = g.ORM, modelImportPath, modelPackage, g.Login
	dir, packageName, err := packageDirectory(repoBase(), "")
	if err != nil {
		return err
	}
	adapter.packageName = packageName
	file := filepath.Join(dir, authAdapterFile)
	if _, err := os.Stat(file); err == nil {
		return fmt.Errorf("auth-adapter: %s already exists; a scaffolded adapter is yours to change, so it is never overwritten", file)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	source, err := adapter.render()
	if err != nil {
		return err
	}
	storage := newGeneratedFiles()
	if err := ensurePackageDir(storage, dir); err != nil {
		return err
	}
	return storage.Write(file, source)
}

// describeAuthModel reads model's key and password fields from the Go files
// in dir.
func describeAuthModel(dir, model, passwordField string) (authAdapter, error) {
	fset := token.NewFileSet()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return authAdapter{}, fmt.Errorf("auth-adapter: reading the models in %s: %w", dir, err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, entry.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			return authAdapter{}, err
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				ts := spec.(*ast.TypeSpec)
				st, ok := ts.Type.(*ast.StructType)
				if !ok || ts.Name.Name != model {
					continue
				}
				return describeAuthStruct(model, st, passwordField)
			}
		}
	}
	return authAdapter{}, fmt.Errorf("auth-adapter: no struct named %s in %s; name the model with --model", model, dir)
}

func describeAuthStruct(model string, st *ast.StructType, passwordField string) (authAdapter, error) {
	adapter := authAdapter{model: model, keyColumn: "id", passwordField: passwordField}
	var hasPassword bool
	for _, field := range st.Fields.List {
		for _, name := range field.Names {
			switch name.Name {
			case "ID":
				ident, ok := field.Type.(*ast.Ident)
				if !ok {
					return authAdapter{}, fmt.Errorf("auth-adapter: %s.ID is not a plain integer or string; write the adapter by hand (see auth.Users)", model)
				}
				adapter.keyField = "ID"
				switch ident.Name {
				case "uint", "uint64", "uint32", "uint16", "uint8":
					adapter.keyKind, adapter.keyBits = "uint", bitsOf(ident.Name)
				case "int", "int64", "int32", "int16", "int8":
					adapter.keyKind, adapter.keyBits = "int", bitsOf(ident.Name)
				case "string":
					adapter.keyKind = "string"
				default:
					return authAdapter{}, fmt.Errorf("auth-adapter: %s.ID is a %s; write the adapter by hand (see auth.Users)", model, ident.Name)
				}
			case passwordField:
				hasPassword = true
			}
		}
	}
	if adapter.keyField == "" {
		return authAdapter{}, fmt.Errorf("auth-adapter: %s has no ID field; write the adapter by hand (see auth.Users)", model)
	}
	if !hasPassword {
		return authAdapter{}, fmt.Errorf("auth-adapter: %s has no %s field holding the password hash; name it with --password", model, passwordField)
	}
	return adapter, nil
}

func bitsOf(name string) int {
	for _, bits := range []string{"8", "16", "32", "64"} {
		if strings.HasSuffix(name, bits) {
			n := 0
			fmt.Sscan(bits, &n)
			return n
		}
	}
	return 64
}

var authAdapterCmd = &cobra.Command{
	Use:   "auth-adapter",
	Short: "Scaffold the auth.Users adapter for a GORM or Bun model, once",
	Long: "Scaffold internal/repos/auth_users.go: an auth.Users over GORM or Bun that finds the\n" +
		"user model by its ID and by the column people sign in with, for\n" +
		"&auth.Provider{Users: repos.AuthUsers{}}. The file is written once and is yours\n" +
		"afterwards. The Lemmego ORM needs none: use ormauth.Users[models.User]().",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		orm, _ := cmd.Flags().GetString("orm")
		model, _ := cmd.Flags().GetString("model")
		login, _ := cmd.Flags().GetString("login")
		password, _ := cmd.Flags().GetString("password")
		if err := (AuthAdapterGenerator{ORM: orm, Model: model, Login: login, Password: password}).Generate(); err != nil {
			return err
		}
		fmt.Println("Auth adapter generated: give repos.AuthUsers{} to auth.Provider's Users.")
		return nil
	},
}

func init() {
	authAdapterCmd.Flags().String("orm", "", "the ORM the model is read with: gorm or bun")
	authAdapterCmd.Flags().String("model", "User", "the user model")
	authAdapterCmd.Flags().String("login", "email", "the column people sign in with")
	authAdapterCmd.Flags().String("password", "Password", "the model's field holding the bcrypt hash")
}
