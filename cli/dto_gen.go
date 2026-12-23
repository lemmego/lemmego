package cli

import (
	_ "embed"
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"path"
	"path/filepath"
	"strings"

	"github.com/iancoleman/strcase"
	"github.com/spf13/cobra"
	"lemmego.org/fsys"
)

//go:embed dto.txt
var dtoStub string

// DTOField is one field of a generated response struct.
type DTOField struct {
	GoName   string
	Type     string
	JSONName string
}

// DTOGenerator writes a response struct — a data transfer object — into the
// project's DTO directory, by default internal/dto, in a package per
// resource with --dir.
type DTOGenerator struct {
	name   string
	dir    string
	model  string
	fields []string
}

func NewDTOGenerator(name, dir, model string, fields []string) *DTOGenerator {
	return &DTOGenerator{name: strings.TrimSpace(name), dir: dir, model: strings.TrimSpace(model), fields: fields}
}

// parseDTOFields reads name:type pairs; with none, the struct has an id.
func parseDTOFields(specs []string) ([]DTOField, error) {
	if len(specs) == 0 {
		specs = []string{"id:string"}
	}
	fields := make([]DTOField, 0, len(specs))
	for _, spec := range specs {
		name, typ, ok := strings.Cut(spec, ":")
		name, typ = strings.TrimSpace(name), strings.TrimSpace(typ)
		if !ok || name == "" || typ == "" {
			return nil, fmt.Errorf("--field %q must be name:type, such as title:string", spec)
		}
		if err := SnakeCase(name); err != nil {
			return nil, fmt.Errorf("--field %q: %w", spec, err)
		}
		if _, err := parser.ParseExpr(typ); err != nil {
			return nil, fmt.Errorf("--field %q: %q is not a Go type", spec, typ)
		}
		fields = append(fields, DTOField{GoName: goFieldName(name), Type: typ, JSONName: name})
	}
	return fields, nil
}

// goInitialisms are written in capitals in a Go name, as golint and the
// standard library write them: UserID, not UserId.
var goInitialisms = map[string]bool{
	"id": true, "url": true, "uri": true, "api": true, "http": true, "json": true,
	"html": true, "ip": true, "uuid": true, "sql": true, "ui": true,
}

// goFieldName is a snake_case name as a Go field: user_id is UserID, so it
// matches a model's field of the same column.
func goFieldName(snake string) string {
	var b strings.Builder
	for _, part := range strings.Split(snake, "_") {
		if goInitialisms[part] {
			b.WriteString(strings.ToUpper(part))
			continue
		}
		b.WriteString(strcase.ToCamel(part))
	}
	return b.String()
}

// modelImport is the import path and package name of the project's models,
// from its go.mod and its configured model path.
func modelImport() (string, string, error) {
	module, err := readGoModulePath(".")
	if err != nil {
		return "", "", fmt.Errorf("--model needs the project's go.mod: %w", err)
	}
	models := filepath.ToSlash(filepath.Clean(Paths().ModelPath))
	if filepath.IsAbs(models) || models == "." || strings.HasPrefix(models, "../") {
		return "", "", fmt.Errorf("--model needs a model path inside the project, and it is %q", Paths().ModelPath)
	}
	return path.Join(module, models), path.Base(models), nil
}

func (g *DTOGenerator) Generate() error {
	if err := SnakeCase(g.name); err != nil {
		return fmt.Errorf("dto name: %w", err)
	}
	fields, err := parseDTOFields(g.fields)
	if err != nil {
		return err
	}
	dir, packageName, err := packageDirectory(Paths().DTOPath, g.dir)
	if err != nil {
		return err
	}
	data := map[string]interface{}{
		"PackageName": packageName,
		"TypeName":    strcase.ToCamel(g.name),
		"Name":        strings.ReplaceAll(g.name, "_", " "),
		"Fields":      fields,
		"Model":       "",
	}
	if g.model != "" {
		if !token.IsIdentifier(g.model) {
			return fmt.Errorf("--model %q must be a model's type name, such as Article", g.model)
		}
		importPath, modelPackage, err := modelImport()
		if err != nil {
			return err
		}
		data["Model"], data["ModelImport"], data["ModelPackage"] = g.model, importPath, modelPackage
	}
	output, err := ParseTemplate(data, dtoStub, CommonFuncs)
	if err != nil {
		return err
	}
	formatted, err := format.Source([]byte(output))
	if err != nil {
		return fmt.Errorf("the generated DTO is not valid Go: %w", err)
	}
	storage := fsys.NewLocalStorage("")
	if err := ensurePackageDir(storage, dir); err != nil {
		return err
	}
	return storage.Write(filepath.Join(dir, g.name+".go"), formatted)
}

var dtoCmd = &cobra.Command{
	Use:   "dto <snake_case_name>",
	Short: "Generate a response struct (a DTO) with JSON tags",
	Long: "Generate a response struct in the project's DTO directory, internal/dto by default.\n" +
		"Put each resource's in its own package with --dir, name its fields with --field,\n" +
		"and with --model write a constructor that copies them from that model.",
	Example: "  lemmego gen dto article --dir articles --model Article --field id:uint64 --field title:string",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, _ := cmd.Flags().GetString("dir")
		model, _ := cmd.Flags().GetString("model")
		fields, _ := cmd.Flags().GetStringArray("field")
		if err := NewDTOGenerator(args[0], dir, model, fields).Generate(); err != nil {
			return err
		}
		fmt.Println("DTO generated successfully.")
		return nil
	},
}

func init() {
	dtoCmd.Flags().String("dir", "", "write into a package below the configured DTO directory, such as articles")
	dtoCmd.Flags().String("model", "", "the model the constructor copies from, such as Article")
	dtoCmd.Flags().StringArray("field", nil, "a field as name:type, such as title:string; repeatable (default id:string)")
}
