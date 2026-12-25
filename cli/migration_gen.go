package cli

import (
	_ "embed"
	"fmt"
	"go/format"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/huh"
	"github.com/gertd/go-pluralize"
	"github.com/spf13/cobra"
)

//go:embed migration.txt
var migrationStub string

var migrationFieldTypes = []string{
	"increments", "bigIncrements", "int", "bigInt", "string", "text", "boolean", "unsignedInt", "unsignedBigInt", "decimal", "dateTime", "time",
}

type MigrationField struct {
	Name               string
	Type               string
	Nullable           bool
	Unique             bool
	Primary            bool
	ForeignConstrained bool
}

type MigrationConfig struct {
	TableName      string
	Fields         []*MigrationField
	PrimaryColumns []string
	UniqueColumns  [][]string
	ForeignColumns [][]string
	Timestamps     bool
}

type MigrationGenerator struct {
	name      string
	tableName string
	fields    []*MigrationField
	version   string

	primaryColumns []string
	uniqueColumns  [][]string
	foreignColumns [][]string
	Timestamps     bool
}

func NewMigrationGenerator(mc *MigrationConfig) *MigrationGenerator {
	// UTC, so two developers in different zones produce versions that sort
	// in the order the migrations were written. A local version written
	// in a zone east of another sorted ahead of a later one from the west,
	// and a migration made after one already applied could sort before it.
	version := time.Now().UTC().Format("20060102150405")
	// Timestamps are not fields: the stub declares them with t.Timestamps()
	// and t.SoftDeletes(), the columns the ORM stamps.
	fields := slices.Clone(mc.Fields)
	return &MigrationGenerator{
		fmt.Sprintf("create_%s_table", mc.TableName),
		mc.TableName,
		fields,
		version,
		mc.PrimaryColumns,
		mc.UniqueColumns,
		mc.ForeignColumns,
		mc.Timestamps,
	}
}

// needsID reports whether the table gets t.ID(): when nothing else is its
// primary key. A table generated from a bare name otherwise had no columns
// at all, and CREATE TABLE with none is refused by every database.
func (mg *MigrationGenerator) needsID() bool {
	if len(mg.primaryColumns) > 0 {
		return false
	}
	for _, field := range mg.fields {
		if field.Primary || field.Name == "id" {
			return false
		}
	}
	return true
}

func (mg *MigrationGenerator) BumpVersion() *MigrationGenerator {
	intVersion, _ := strconv.Atoi(mg.version)
	mg.version = fmt.Sprintf("%d", intVersion+1)
	return mg
}

// MIGRATIONS_DIR still wins, because it is what the migrate command itself
// reads — the two have to agree about where migrations live.
func (mg *MigrationGenerator) GetPackagePath() string {
	if dir := os.Getenv("MIGRATIONS_DIR"); dir != "" {
		return dir
	}
	return Paths().MigrationPath
}

func (mg *MigrationGenerator) GetStub() string {
	return migrationStub
}

func (mg *MigrationGenerator) Generate(appendable ...[]byte) error {
	fs := newGeneratedFiles()
	parts := strings.Split(mg.GetPackagePath(), "/")
	packageName := mg.GetPackagePath()

	if len(parts) > 0 {
		packageName = parts[len(parts)-1]
	}

	tmplData := map[string]interface{}{
		"PackageName":    packageName,
		"Name":           mg.name,
		"TableName":      mg.tableName,
		"Version":        mg.version,
		"Fields":         mg.fields,
		"PrimaryColumns": mg.primaryColumns,
		"UniqueColumns":  mg.uniqueColumns,
		"ForeignColumns": mg.foreignColumns,
		"Timestamps":     mg.Timestamps,
		"AddID":          mg.needsID(),
	}

	// Always present, because every stub ends with {{.Appendable}} and a key
	// that is absent renders as the literal "<no value>" into generated source.
	tmplData["Appendable"] = ""
	if len(appendable) > 0 {
		tmplData["Appendable"] = string(appendable[0])
	}

	output, err := ParseTemplate(tmplData, mg.GetStub(), CommonFuncs)

	if err != nil {
		return err
	}
	formatted, err := format.Source([]byte(output))
	if err != nil {
		return fmt.Errorf("formatting the generated migration: %w\n%s", err, output)
	}
	output = string(formatted)

	if err := ensurePackageDir(fs, mg.GetPackagePath()); err != nil {
		return err
	}

	err = fs.Write(mg.GetPackagePath()+"/"+mg.version+"_"+mg.name+".go", []byte(output))

	if err != nil {
		return err
	}

	return nil
}

func (mg *MigrationGenerator) Command() *cobra.Command {
	return migrationCmd
}

var migrationCmd = &cobra.Command{
	Use:   "migration",
	Short: "Generate a simple migration file",
	Long:  `Generate a simple migration file`,
	Run: func(cmd *cobra.Command, args []string) {
		var tableName string
		var fields []*MigrationField

		primaryColumns := []string{}
		uniqueColumns := []string{}
		foreignColumns := []string{}
		timestamps := false
		selectedPrimaryColumns := []string{}
		selectedUniqueColumns := []string{}
		selectedForeignColumns := []string{}

		if !shouldRunInteractively && len(args) == 0 {
			fmt.Println("Please provide a table name")
			return
		}

		if shouldRunInteractively && len(args) == 0 {
			nameForm := huh.NewForm(
				huh.NewGroup(
					huh.NewInput().
						Title("Enter the table name in snake_case and plular form").
						Value(&tableName).
						Validate(SnakeCase),
				),
			)

			err := nameForm.Run()
			if err != nil {
				return
			}

			for {
				var fieldName, fieldType string
				var attrs = []string{"Nullable", "Unique", "Primary", "ForeignConstrained"}
				var selectedAttrs []string

				fieldNameForm := huh.NewForm(
					huh.NewGroup(
						huh.NewInput().
							Title("Enter the field name in snake_case").
							Value(&fieldName).
							Validate(SnakeCaseEmptyAllowed),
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
							Title("Enter the data type").
							Options(huh.NewOptions(migrationFieldTypes...)...).
							Value(&fieldType),
						huh.NewMultiSelect[string]().
							Title("Press x to mark the attributes that apply to this field").
							Options(huh.NewOptions(attrs...)...).
							Value(&selectedAttrs),
					),
				)

				err = fieldTypeForm.Run()
				if err != nil {
					return
				}

				fields = append(fields, &MigrationField{
					Name:               fieldName,
					Type:               fieldType,
					Nullable:           slices.Contains(selectedAttrs, "Nullable"),
					Unique:             slices.Contains(selectedAttrs, "Unique"),
					Primary:            slices.Contains(selectedAttrs, "Primary"),
					ForeignConstrained: slices.Contains(selectedAttrs, "ForeignConstrained"),
				})

				primaryColumns = append(primaryColumns, fieldName)
				uniqueColumns = append(uniqueColumns, fieldName)
				foreignColumns = append(foreignColumns, fieldName)
			}

			constraintForm := huh.NewForm(
				huh.NewGroup(
					huh.NewMultiSelect[string]().
						Title("Press x to mark the primary key columns").
						Options(huh.NewOptions(primaryColumns...)...).
						Value(&selectedPrimaryColumns),
					huh.NewMultiSelect[string]().
						Title("Press x to mark the unique key columns").
						Options(huh.NewOptions(uniqueColumns...)...).
						Value(&selectedUniqueColumns),
					huh.NewMultiSelect[string]().
						Title("Press x to mark the foreign key columns").
						Options(huh.NewOptions(foreignColumns...)...).
						Value(&selectedForeignColumns),
					huh.NewConfirm().
						Title("Do you want timestamp fields (created_at, updated_at, deleted_at) ?").
						Value(&timestamps),
				),
			)

			err = constraintForm.Run()
			if err != nil {
				return
			}
		} else {
			tableName = args[0]
		}

		mg := NewMigrationGenerator(&MigrationConfig{
			TableName:      tableName,
			Fields:         fields,
			PrimaryColumns: selectedPrimaryColumns,
			UniqueColumns:  [][]string{selectedUniqueColumns},
			ForeignColumns: [][]string{selectedForeignColumns},
			Timestamps:     timestamps,
		})
		err := mg.Generate()
		if err != nil {
			fmt.Println(err)
			return
		}
		fmt.Println("Migration generated successfully.")
	},
}

func guessPluralizedTableNameFromColumnName(columnName string) string {
	pluralize := pluralize.NewClient()
	if strings.HasSuffix(columnName, "id") {
		nameParts := strings.Split(columnName, "_")
		if len(nameParts) > 1 {
			return pluralize.Plural(nameParts[len(nameParts)-2])
		}
		return pluralize.Plural(nameParts[0])
	}
	return pluralize.Plural(columnName)
}
