package cli

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/iancoleman/strcase"
	"github.com/spf13/cobra"

	"lemmego.org/codegen"
	"lemmego.org/codegen/load"
	"lemmego.org/fsys"
)

// FactoryGenerator scaffolds a test factory for one model, once: it reads
// the model's fields with go/types and gives each a plausible fake value by
// its name and type. The file is the project's afterwards, so an existing
// one is never overwritten.
type FactoryGenerator struct {
	model string
	dir   string
}

func NewFactoryGenerator(model, dir string) *FactoryGenerator {
	return &FactoryGenerator{model: strings.TrimSpace(model), dir: dir}
}

// factoryBase is where factories go: a factories package beside the models.
func factoryBase() string {
	return filepath.Join(filepath.Dir(filepath.Clean(Paths().ModelPath)), "factories")
}

func (g *FactoryGenerator) Generate() error {
	typeName := g.model
	if !token.IsIdentifier(typeName) || !token.IsExported(typeName) {
		return fmt.Errorf("factory: %q is not a model name; give the model's type, such as Post", g.model)
	}
	dir, packageName, err := packageDirectory(factoryBase(), g.dir)
	if err != nil {
		return err
	}
	modelImportPath, modelPackage, err := modelImport()
	if err != nil {
		return err
	}
	file := filepath.Join(dir, strcase.ToSnake(typeName)+".go")
	if _, err := os.Stat(file); err == nil {
		return fmt.Errorf("factory: %s already exists; a scaffolded factory is yours to change, so it is never overwritten", file)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	model, err := loadModel(modelImportPath, typeName)
	if err != nil {
		return err
	}
	source, err := renderFactory(packageName, modelImportPath, modelPackage, typeName, model)
	if err != nil {
		return err
	}
	storage := fsys.NewLocalStorage("")
	if err := ensurePackageDir(storage, dir); err != nil {
		return err
	}
	return storage.Write(file, source)
}

// loadModel type-checks the models package and returns the named struct.
func loadModel(importPath, name string) (*types.Struct, error) {
	project, err := codegen.Open(".")
	if err != nil {
		return nil, err
	}
	pkgs, err := load.Packages(project, importPath)
	if err != nil {
		return nil, fmt.Errorf("factory: reading %s: %w", importPath, err)
	}
	for _, pkg := range pkgs {
		if pkg.PkgPath != importPath || pkg.Types == nil {
			continue
		}
		object := pkg.Types.Scope().Lookup(name)
		if object == nil {
			return nil, fmt.Errorf("factory: %s has no type %s", importPath, name)
		}
		model, ok := object.Type().Underlying().(*types.Struct)
		if !ok {
			return nil, fmt.Errorf("factory: %s.%s is not a struct", importPath, name)
		}
		return model, nil
	}
	return nil, fmt.Errorf("factory: the models package %s was not found", importPath)
}

// factoryField is one line of a scaffolded definition: a field and its fake
// value, or a comment saying what to do about a field the scaffold leaves.
type factoryField struct {
	Name    string
	Value   string // a Go expression, or "" for a comment-only line
	Comment string
}

// factoryFields gives each field of the model a fake value by its name and
// type, skipping what the database or the ORM fills: the primary key, the
// timestamps, relations.
func factoryFields(model *types.Struct, modelPackage, typeName string) []factoryField {
	var fields []factoryField
	for i := 0; i < model.NumFields(); i++ {
		field := model.Field(i)
		if !field.Exported() || field.Embedded() {
			continue
		}
		tag := reflect.StructTag(model.Tag(i))
		name := field.Name()
		lower := strings.ToLower(name)
		switch {
		case isPrimaryKey(name, tag), lower == "createdat", lower == "updatedat", lower == "deletedat":
			continue
		case strings.HasSuffix(name, "ID") && len(name) > 2:
			parent := strings.TrimSuffix(name, "ID")
			fields = append(fields, factoryField{Name: name, Comment: fmt.Sprintf(
				"%s: link a %s with factory.For(&%s, func(v *%s.%s, p *%s.%s) { v.%s = p.ID }) or factory.ForNew(%s, …)",
				name, strcase.ToDelimited(parent, ' '), strcase.ToLowerCamel(parent), modelPackage, typeName, modelPackage, parent, name, parent)})
			continue
		}
		if value, ok := fakeValue(lower, field.Type()); ok {
			fields = append(fields, factoryField{Name: name, Value: value})
		} else if !isRelation(field.Type()) {
			fields = append(fields, factoryField{Name: name, Comment: fmt.Sprintf("%s: %s", name, types.TypeString(field.Type(), types.RelativeTo(field.Pkg())))})
		}
	}
	return fields
}

func isPrimaryKey(name string, tag reflect.StructTag) bool {
	for _, key := range []string{"orm", "gorm", "bun"} {
		value := strings.ToLower(tag.Get(key))
		if strings.Contains(value, "primarykey") || strings.Contains(value, ",pk") || value == "pk" {
			return true
		}
	}
	return name == "ID"
}

// isRelation reports a field holding other models: a struct (not a time), a
// pointer to one, or a slice of either.
func isRelation(t types.Type) bool {
	switch t := t.(type) {
	case *types.Pointer:
		return isRelation(t.Elem())
	case *types.Slice:
		return isRelation(t.Elem())
	case *types.Named:
		if obj := t.Obj(); obj.Pkg() != nil && obj.Pkg().Path() == "time" {
			return false
		}
		_, ok := t.Underlying().(*types.Struct)
		return ok
	}
	return false
}

// fakeValue is the fake value for a field of type t named lower (lowercased),
// or false for a type the scaffold leaves to the project.
func fakeValue(lower string, t types.Type) (string, bool) {
	if named, ok := t.(*types.Named); ok {
		obj := named.Obj()
		if obj.Pkg() != nil && obj.Pkg().Path() == "time" && obj.Name() == "Time" {
			return "f.Past()", true
		}
		return "", false // an enum or a value type of the project's: its own choice
	}
	basic, ok := t.(*types.Basic)
	if !ok {
		return "", false
	}
	switch {
	case basic.Info()&types.IsString != 0:
		return stringValue(lower), true
	case basic.Info()&types.IsBoolean != 0:
		return "f.Bool()", true
	case basic.Info()&types.IsInteger != 0:
		if basic.Kind() == types.Int {
			return "f.Int(1, 1000)", true
		}
		return basic.Name() + "(f.Int(1, 1000))", true
	case basic.Info()&types.IsFloat != 0:
		if basic.Kind() == types.Float64 {
			return "f.Float64(1, 1000)", true
		}
		return basic.Name() + "(f.Float64(1, 1000))", true
	}
	return "", false
}

func stringValue(lower string) string {
	switch {
	case strings.Contains(lower, "email"):
		return "f.Unique().Email()"
	case lower == "firstname" || lower == "givenname":
		return "f.FirstName()"
	case lower == "lastname" || lower == "surname" || lower == "familyname":
		return "f.LastName()"
	case lower == "username" || lower == "login" || lower == "handle":
		return "f.Unique().Username()"
	case strings.HasSuffix(lower, "name") && !strings.Contains(lower, "file"):
		return "f.Name()"
	case strings.Contains(lower, "phone"):
		return "f.Phone()"
	case strings.Contains(lower, "company"):
		return "f.Company()"
	case strings.Contains(lower, "url") || strings.Contains(lower, "website"):
		return "f.URL()"
	case lower == "slug":
		return "f.Unique().Slug(3)"
	case lower == "title" || lower == "subject" || lower == "headline":
		return "f.Sentence(4)"
	case lower == "body" || lower == "content" || lower == "description" || lower == "bio" ||
		lower == "summary" || lower == "text" || lower == "notes" || lower == "message":
		return "f.Paragraph()"
	case strings.Contains(lower, "password"):
		return `"password"`
	case strings.Contains(lower, "uuid") || strings.Contains(lower, "token"):
		return "f.UUID()"
	}
	return "f.Word()"
}

func renderFactory(packageName, modelImportPath, modelPackage, typeName string, model *types.Struct) ([]byte, error) {
	fields := factoryFields(model, modelPackage, typeName)
	var b bytes.Buffer
	fmt.Fprintf(&b, "package %s\n\nimport (\n\t\"lemmego.org/factory\"\n\t\"lemmego.org/fake\"\n\n\t%q\n)\n\n", packageName, modelImportPath)
	fmt.Fprintf(&b, "// %s makes %s.%s values for tests — a.Make(factories.%s) unsaved,\n", typeName, modelPackage, typeName, typeName)
	fmt.Fprintf(&b, "// a.Create(factories.%s) saved — each from a fresh definition, its values\n", typeName)
	b.WriteString("// drawn from the test's seeded Faker. Add states beside it:\n//\n")
	fmt.Fprintf(&b, "//\tvar %sWithX = factory.Set(func(v *%s.%s) { /* … */ })\n//\n", typeName, modelPackage, typeName)
	fmt.Fprintf(&b, "// Scaffolded once by `lemmego gen factory %s`; it is yours to change.\n", typeName)
	fmt.Fprintf(&b, "var %s = factory.New(func(f *fake.Faker) %s.%s {\n\treturn %s.%s{\n", typeName, modelPackage, typeName, modelPackage, typeName)
	for _, field := range fields {
		if field.Value == "" {
			fmt.Fprintf(&b, "\t\t// %s\n", field.Comment)
			continue
		}
		fmt.Fprintf(&b, "\t\t%s: %s,\n", field.Name, field.Value)
	}
	b.WriteString("\t}\n})\n")
	formatted, err := format.Source(b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("factory: the scaffold did not format: %w\n%s", err, b.Bytes())
	}
	return formatted, nil
}

var factoryCmd = &cobra.Command{
	Use:   "factory <Model>",
	Short: "Scaffold a test factory for a model, once",
	Long: "Scaffold a test factory for a model into a factories package beside the models: a\n" +
		"factory.New definition giving each field a fake value by its name and type, read from the\n" +
		"model with go/types. The primary key and timestamps are left to the database; a foreign\n" +
		"key gets a comment showing factory.For. The file is written once and is yours afterwards;\n" +
		"an existing one is never overwritten.",
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, _ := cmd.Flags().GetString("dir")
		if err := NewFactoryGenerator(args[0], dir).Generate(); err != nil {
			return err
		}
		fmt.Println("Factory generated successfully.")
		return nil
	},
}

func init() {
	factoryCmd.Flags().String("dir", "", "write into a package below the factories directory, such as billing")
}
