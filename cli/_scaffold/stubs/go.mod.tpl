module {{.ModuleName}}

go 1.27

require (
	{{- if .HasTempl}}
	github.com/a-h/templ {{.Version "github.com/a-h/templ"}}
	{{- end}}
	github.com/spf13/cobra {{.Version "github.com/spf13/cobra"}}
	lemmego.org {{.Version "lemmego.org"}}
)

require (
	{{- if and .FrontendHasTempl (not .InertiaProvider)}}
	{{- end}}
	{{- if eq (printf "%s" .SQLDriver) "sqlite"}}
	github.com/glebarez/go-sqlite {{.Version "github.com/glebarez/go-sqlite"}}
	{{- else if eq (printf "%s" .SQLDriver) "mysql"}}
	github.com/go-sql-driver/mysql {{.Version "github.com/go-sql-driver/mysql"}}
	{{- else if eq (printf "%s" .SQLDriver) "postgres"}}
	github.com/jackc/pgx/v5 {{.Version "github.com/jackc/pgx/v5"}}
	{{- else if eq (printf "%s" .SQLDriver) "libsql"}}
	github.com/tursodatabase/libsql-client-go {{.Version "github.com/tursodatabase/libsql-client-go"}}
	{{- end}}
	{{- if eq .FilesystemDisk "s3"}}
	{{- end}}
	{{- if .UseMCP}}
	{{- end}}
	{{- if .HasCache}}
	{{- end}}
	{{- if .HasQueue}}
	{{- end}}
	{{- if .EnableAuth}}
	{{- end}}
	{{- if .UseGPA}}
	{{- end}}
	{{- if .UseORMConnector}}
	{{- if .UseGPA}}
	{{- end}}
	{{- end}}
	{{- if .UseGormConnector}}
	{{- if .UseGPA}}
	{{- end}}
	{{- end}}
	{{- if .UseBunConnector}}
	{{- if .UseGPA}}
	{{- end}}
	{{- end}}
	{{- if .InertiaProvider}}
	{{- end}}
)
