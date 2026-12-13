package apptest

import (
	"net/http"
	"reflect"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
)

func TestOptionsSetApplicationConfiguration(t *testing.T) {
	var o options
	settings := config.M{"app": config.M{"name": "test"}}
	var provider app.Provider
	WithConfig(settings)(&o)
	WithProviders(provider)(&o)
	WithRoutes(func(app.App) {})(&o)
	WithMiddlewares(func(app.Context) error { return nil })(&o)
	WithHTTPMiddlewares(func(next http.Handler) http.Handler { return next })(&o)
	WithErrMap(app.ErrMap{})(&o)
	WithStrictSSR()(&o)
	WithBaseURL("https://tenant.example.test")(&o)
	WithWorkingDir("/tmp/project")(&o)
	WithoutChdir()(&o)
	WithSharedCache()(&o)

	if o.config == nil || o.config["app"] == nil {
		t.Error("WithConfig did not store the supplied config")
	}
	if len(o.providers) != 1 || len(o.routes) != 1 || len(o.middlewares) != 1 || len(o.httpMiddlewares) != 1 {
		t.Errorf("variadic options did not append their inputs: %+v", o)
	}
	if o.errMap == nil || !o.strictSSR || o.baseURL != "https://tenant.example.test" {
		t.Errorf("application options were not applied: %+v", o)
	}
	if o.workingDir != "/tmp/project" || !o.keepWorkingDir || !o.sharedCache {
		t.Errorf("working-directory or cache options were not applied: %+v", o)
	}
}

func TestDatabaseAndCSRFOptions(t *testing.T) {
	tests := []struct {
		name string
		opt  Option
		want options
	}{
		{name: "postgres migrated", opt: WithScratchDB(), want: options{serverScratch: true, migrate: true}},
		{name: "postgres no migrate", opt: WithScratchDBNoMigrate(), want: options{serverScratch: true}},
		{name: "postgres admin", opt: WithScratchDBAdmin("postgres://admin"), want: options{serverScratch: true, migrate: true, adminDSN: "postgres://admin"}},
		{name: "sqlite migrated", opt: WithScratchSQLite(), want: options{sqlite: true, migrate: true}},
		{name: "sqlite no migrate", opt: WithScratchSQLiteNoMigrate(), want: options{sqlite: true}},
		{name: "libsql migrated", opt: WithScratchLibSQL(), want: options{libsql: true, migrate: true}},
		{name: "libsql no migrate", opt: WithScratchLibSQLNoMigrate(), want: options{libsql: true}},
		{name: "csrf omitted", opt: WithoutCSRFToken(), want: options{skipCSRF: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got options
			tt.opt(&got)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("option produced %+v, want %+v", got, tt.want)
			}
		})
	}
}
