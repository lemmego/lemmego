package ormconnector

import (
	"strings"
	"testing"

	"lemmego.org/config"
)

func TestSQLConfigReportsInvalidSelections(t *testing.T) {
	tests := []struct {
		name       string
		value      config.M
		selectName string
		want       string
	}{
		{name: "missing selection", value: config.M{}, want: "sql.default is not configured"},
		{name: "missing named selection", value: config.M{"analytics": "missing", "connections": config.M{}}, selectName: "analytics", want: "sql.connections.missing is not configured"},
		{name: "missing driver", value: config.M{"default": "bad", "connections": config.M{"bad": config.M{"database": "app"}}}, want: "needs a driver"},
		{name: "missing database and url", value: config.M{"default": "bad", "connections": config.M{"bad": config.M{"driver": "sqlite"}}}, want: "needs a database or a url"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sqlSettings := config.New(config.M{"sql": tt.value})
			_, _, err := sqlConfig(sqlSettings, tt.selectName)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("sqlConfig error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestSQLConfigReadsNamedSQLiteAndRemoteURLSettings(t *testing.T) {
	sqlSettings := config.New(config.M{"sql": config.M{
		"default":   "local",
		"analytics": "remote",
		"connections": config.M{
			"local": config.M{"driver": "sqlite", "database": ":memory:"},
			"remote": config.M{
				"driver": "postgres", "url": "https://db.example.test", "host": "db.example.test",
				"options": config.M{"authToken": "test-token"},
			},
		},
	}})

	local, selected, err := sqlConfig(sqlSettings, "")
	if err != nil || selected != "local" || local.Database != ":memory:" {
		t.Fatalf("default config = %+v, %q, %v", local, selected, err)
	}
	remote, selected, err := sqlConfig(sqlSettings, "analytics")
	if err != nil || selected != "remote" || remote.ConnectionURL != "https://db.example.test" || remote.Options["authToken"] != "test-token" {
		t.Fatalf("named config = %+v, %q, %v", remote, selected, err)
	}
}

func TestOptionsToParamsHandlesEmptyAndPopulatedMaps(t *testing.T) {
	if got := optionsToParams(nil); got != "" {
		t.Fatalf("empty options = %q, want empty string", got)
	}
	got := optionsToParams(map[string]any{"sslmode": "require", "connect_timeout": 5})
	if !strings.Contains(got, "sslmode=require") || !strings.Contains(got, "connect_timeout=5") {
		t.Fatalf("options params = %q", got)
	}
}
