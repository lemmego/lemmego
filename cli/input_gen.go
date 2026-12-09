package cli

import (
	_ "embed"
	"fmt"
	"path/filepath"
	"slices"

	"lemmego.org/fsys"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"
)

//go:embed input.txt
var inputStub string

var inputFieldTypes = []string{
	"int", "uint", "int64", "uint64", "float64", "string", "bool", "time.Time", "file", "custom",
}

type InputField struct {
	Name         string
	Type         string
	Required     bool
	Unique       bool
	Table        string
	WhereClauses []map[string]interface{}
}

type InputConfig struct {
	Name   string
	Fields []*InputField
	Dir    string
}

// HasUnique reports whether any field needs a uniqueness check, so the
// template imports db only when it will use it. An unused import does not
// compile, so importing it unconditionally would emit a file that does not
// build.
func (c InputConfig) HasUnique() bool {
	for _, field := range c.Fields {
		if field.Unique {
			return true
		}
	}
	return false
}

type InputGenerator struct {
	name   string
	fields []*InputField
	dir    string
}

func NewInputGenerator(mc *InputConfig) *InputGenerator {
	return &InputGenerator{name: mc.Name, fields: mc.Fields, dir: mc.Dir}
}

func (ig *InputGenerator) GetPackagePath() string {
	return Paths().InputPath
}

func (ig *InputGenerator) GetStub() string {
	return inputStub
}

func (ig *InputGenerator) Generate(appendable ...[]byte) error {
	fs := fsys.NewLocalStorage("")
	dir, packageName, err := packageDirectory(ig.GetPackagePath(), ig.dir)
	if err != nil {
		return err
	}

	tmplData := map[string]interface{}{
		"PackageName": packageName,
		"InputName":   ig.name,
		"Fields":      ig.fields,
		// The template imports db only when a field needs a uniqueness
		// check, because an unused import does not compile.
		"HasUnique": InputConfig{Fields: ig.fields}.HasUnique(),
	}

	// Always present, because every stub ends with {{.Appendable}} and a key
	// that is absent renders as the literal "<no value>" into generated source.
	tmplData["Appendable"] = ""
	if len(appendable) > 0 {
		tmplData["Appendable"] = string(appendable[0])
	}

	output, err := ParseTemplate(tmplData, ig.GetStub(), CommonFuncs)

	if err != nil {
		return err
	}

	if err := ensurePackageDir(fs, dir); err != nil {
		return err
	}

	err = fs.Write(filepath.Join(dir, ig.name+"_input.go"), []byte(output))

	if err != nil {
		return err
	}

	return nil
}

func init() {
	inputCmd.Flags().String("dir", "", "write into a package below the configured input directory, such as users/admin")
}

func (ig *InputGenerator) Command() *cobra.Command {
	return inputCmd
}

var inputCmd = &cobra.Command{
	Use:   "input",
	Short: "Generate a request input",
	Long:  `Generate a request input`,
	Run: func(cmd *cobra.Command, args []string) {
		var inputName string
		var fields []*InputField

		if !shouldRunInteractively && len(args) == 0 {
			fmt.Println("Please provide an input name")
			return
		}

		if shouldRunInteractively {
			nameForm := huh.NewForm(
				huh.NewGroup(
					huh.NewInput().
						Title("Enter the input name in snake_case").
						Value(&inputName).
						Validate(SnakeCase),
				),
			)
			err := nameForm.Run()
			if err != nil {
				return
			}

			for {
				var fieldName, fieldType string
				const required = "Required"
				const unique = "Unique"
				selectedAttrs := []string{}
				tableNameForUniqueField := ""
				fieldNameForm := huh.NewForm(
					huh.NewGroup(
						huh.NewInput().
							Title("Enter the field name in snake_case").
							Validate(SnakeCaseEmptyAllowed).
							Value(&fieldName),
					),
				)
				err := fieldNameForm.Run()
				if err != nil {
					return
				}
				if fieldName == "" {
					break
				}
				fieldTypeForm := huh.NewForm(
					huh.NewGroup(
						huh.NewSelect[string]().
							Title("What should the data type be?").
							Options(huh.NewOptions(inputFieldTypes...)...).
							Value(&fieldType),
					),
				)
				err = fieldTypeForm.Run()
				if err != nil {
					return
				}

				if fieldType == "custom" {
					fieldTypeForm := huh.NewForm(
						huh.NewGroup(
							huh.NewInput().
								Title("Enter the data type (You'll need to import it if necessary)").
								Value(&fieldType),
						),
					)
					err = fieldTypeForm.Run()
					if err != nil {
						return
					}
				}
				selectedAttrsForm := huh.NewForm(
					huh.NewGroup(
						huh.NewMultiSelect[string]().
							Title("Press x to select the attributes").
							Options(huh.NewOptions(required, unique)...).
							Value(&selectedAttrs),
					),
				)
				err = selectedAttrsForm.Run()
				if err != nil {
					return
				}

				if slices.Contains(selectedAttrs, unique) {
					err := huh.NewInput().
						Title("Which db table should be checked for uniqueness?").Value(&tableNameForUniqueField).Run()
					if err != nil {
						return
					}
				}

				fields = append(fields, &InputField{
					Name:     fieldName,
					Type:     fieldType,
					Required: slices.Contains(selectedAttrs, required),
					Unique:   slices.Contains(selectedAttrs, unique),
					Table:    tableNameForUniqueField,
				})
			}
		} else {
			inputName = args[0]
		}

		dir, _ := cmd.Flags().GetString("dir")
		ig := NewInputGenerator(&InputConfig{Name: inputName, Fields: fields, Dir: dir})
		err := ig.Generate()
		if err != nil {
			fmt.Println(err)
			return
		}
		fmt.Println("Input generated successfully.")
	},
}
