package gormconnector

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"

	"lemmego.org/api/app"
	"lemmego.org/cli"
	"lemmego.org/fsys"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"
)

//go:embed model.txt
var modelStub string

var modelFieldTypes = []string{
	"int", "uint", "int64", "uint64", "float64", "string", "bool", "time.Time", "relation", "custom",
}

var modelRelations = []string{
	RelationOneToOne,
	RelationOneToMany,
	RelationManyToOne,
	RelationManyToMany,
}

var CommonModelFields = []*ModelField{
	{
		Name:     "id",
		Type:     "uint64",
		Required: true,
		Primary:  true,
	},
	{
		Name:     "created_at",
		Type:     "time.Time",
		Required: true,
	},
	{
		Name:     "updated_at",
		Type:     "time.Time",
		Required: true,
	},
	{
		Name:     "deleted_at",
		Type:     "time.Time",
		Required: true,
	},
}

const (
	RelationOneToOne   = "one_to_one"
	RelationOneToMany  = "one_to_many"
	RelationManyToOne  = "many_to_one"
	RelationManyToMany = "many_to_many"
)

type ModelField struct {
	Name               string
	Type               string
	Required           bool
	Unique             bool
	Primary            bool
	ForeignConstrained bool
	Relation           string
}

type ModelConfig struct {
	Name   string
	Fields []*ModelField
}

type ModelGenerator struct {
	name   string
	fields []*ModelField
}

type DBTag struct {
	Name     string
	Argument string
}

type DBTagBuilder struct {
	tags       []*DBTag
	driverName string
}

func NewDBTagBuilder(tags []*DBTag, driverName string) *DBTagBuilder {
	return &DBTagBuilder{tags, driverName}
}

func (mtb *DBTagBuilder) Add(name, argument string) *DBTagBuilder {
	mtb.tags = append(mtb.tags, &DBTag{name, argument})
	return mtb
}

func (mtb *DBTagBuilder) Build() string {
	// Build the tag string in this format: gorm:"tagName1:tagArgument1,tagName2:tagArgument2".
	// If the argument is empty, it's omitted: gorm:"tagName1,tagName2".
	var tagStrs []string
	for _, t := range mtb.tags {
		if t.Argument != "" {
			tagStrs = append(tagStrs, fmt.Sprintf(`%s:%s`, t.Name, t.Argument))
		} else {
			tagStrs = append(tagStrs, t.Name)
		}
	}
	if len(tagStrs) == 0 {
		return ""
	}
	return fmt.Sprintf("%s:", mtb.driverName) + "\"" + strings.Join(tagStrs, ",") + "\""
}

func NewModelGenerator(mc *ModelConfig) *ModelGenerator {
	return &ModelGenerator{mc.Name, mc.Fields}
}

func (mg *ModelGenerator) GetPackagePath() string {
	return "internal/models"
}

func (mg *ModelGenerator) GetStub() string {
	return modelStub
}

func (mg *ModelGenerator) render(appendable ...[]byte) (string, error) {
	parts := strings.Split(mg.GetPackagePath(), "/")
	packageName := mg.GetPackagePath()

	if len(parts) > 0 {
		packageName = parts[len(parts)-1]
	}

	tmplData := map[string]interface{}{
		"PackageName": packageName,
		"ModelName":   mg.name,
		"Fields":      mg.fields,
		"Appendable":  "",
		"UsesTime":    modelUsesTime(mg.fields),
	}

	if len(appendable) > 0 {
		tmplData["Appendable"] = string(appendable[0])
	}

	return cli.ParseTemplate(tmplData, mg.GetStub(), cli.CommonFuncs)
}

func modelUsesTime(fields []*ModelField) bool {
	for _, field := range fields {
		if field != nil && field.Type == "time.Time" {
			return true
		}
	}
	return false
}

func (mg *ModelGenerator) Generate(appendable ...[]byte) error {
	fs := fsys.NewLocalStorage("")
	output, err := mg.render(appendable...)

	if err != nil {
		return err
	}

	if exists, _ := fs.Exists(mg.GetPackagePath()); exists {
		err = fs.Write(mg.GetPackagePath()+"/"+mg.name+".go", []byte(output))

		if err != nil {
			return err
		}
	} else {
		fs.CreateDirectory(mg.GetPackagePath())
		err = fs.Write(mg.GetPackagePath()+"/"+mg.name+".go", []byte(output))

		if err != nil {
			return err
		}
	}

	return nil
}

var genGormModelCmd = func(a app.App) *cobra.Command {
	return &cobra.Command{
		Use:   "gorm:model",
		Short: "Generate a GORM model",
		Long:  `Generate a GORM model`,
		Run: func(cmd *cobra.Command, args []string) {
			var shouldRunInteractively bool
			cmd.PersistentFlags().BoolVarP(&shouldRunInteractively, "interactive", "i", false, "Run interactively")
			var modelName string
			var fields []*ModelField

			fields = append(fields, CommonModelFields...)

			if !shouldRunInteractively && len(args) == 0 {
				fmt.Println("Please provide a model name")
				return
			}

			if shouldRunInteractively && len(args) == 0 {
				nameForm := huh.NewForm(
					huh.NewGroup(
						huh.NewInput().
							Title("Enter the model name in snake_case and singular form").
							Value(&modelName).
							Validate(cli.SnakeCase),
					),
				)
				err := nameForm.Run()
				if err != nil {
					return
				}

				for {
					var fieldName, fieldType, relation string
					const required = "Required"
					const unique = "Unique"
					const primary = "Primary"
					selectedAttrs := []string{}

					fieldNameForm := huh.NewForm(
						huh.NewGroup(
							huh.NewInput().
								Title("Enter the field name in snake_case.\nThe following fields will be provided:\nid, created_at, updated_at, deleted_at").
								Validate(cli.SnakeCaseEmptyAllowed).
								Validate(
									cli.NotIn(
										[]string{"id", "created_at", "updated_at", "deleted_at"},
										"No need, this field will be provided",
									),
								).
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
								Options(huh.NewOptions(modelFieldTypes...)...).
								Value(&fieldType),
						),
					)
					err = fieldTypeForm.Run()
					if err != nil {
						return
					}

					if fieldType == "relation" {
						relationForm := huh.NewForm(
							huh.NewGroup(
								huh.NewSelect[string]().
									Title("Enter the relation type").
									Options(huh.NewOptions(modelRelations...)...).
									Value(&relation),
							),
						)
						err = relationForm.Run()
						if err != nil {
							return
						}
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

					if fieldType != "relation" {
						selectedAttrsForm := huh.NewForm(
							huh.NewGroup(
								huh.NewMultiSelect[string]().
									Title("Press x to select the attributes").
									Options(huh.NewOptions(required, unique, primary)...).
									Value(&selectedAttrs),
							),
						)
						err = selectedAttrsForm.Run()
						if err != nil {
							return
						}
					}

					fields = append(
						fields,
						&ModelField{
							Name:     fieldName,
							Type:     fieldType,
							Required: slices.Contains(selectedAttrs, required),
							Unique:   slices.Contains(selectedAttrs, unique),
							Primary:  slices.Contains(selectedAttrs, primary),
							Relation: relation,
						},
					)
				}
			} else {
				modelName = args[0]
			}

			mg := NewModelGenerator(&ModelConfig{Name: modelName, Fields: fields})
			err := mg.Generate()
			if err != nil {
				fmt.Println(err)
				return
			}
			fmt.Println("Model generated successfully.")
		},
	}
}
