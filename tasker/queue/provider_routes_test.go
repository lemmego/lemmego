package queue

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/tasker/web"
)

func TestProviderAddRoutesRequiresServerAndResolvedConfig(t *testing.T) {
	provider := &Provider{}
	callback := provider.AddRoutes()
	withoutServer := app.Configure(app.WithConfig(config.M{"app": config.M{"env": "test"}}))
	callback(withoutServer)
	response := httptest.NewRecorder()
	withoutServer.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/admin/jobs/", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("route without a management server returned %d", response.Code)
	}

	providerApp := app.Configure(app.WithConfig(config.M{"app": config.M{"env": "test"}}), app.WithProviders([]app.Provider{
		app.ProviderFunc(func(ctx *app.ProviderContext) error {
			return ctx.Register[*web.Server](newWebServer(nil, nil, "/admin/jobs"))
		}),
	}))
	if err := providerApp.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = providerApp.Shutdown(context.Background()) })

	callback(providerApp)
	response = httptest.NewRecorder()
	providerApp.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/admin/jobs/", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("route without resolved config returned %d", response.Code)
	}

	provider.resolved = &Config{RoutePrefix: "/admin/jobs"}
	callback(providerApp)
	response = httptest.NewRecorder()
	providerApp.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/admin/jobs/", nil))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("mounted management route returned %d, want its default closed response", response.Code)
	}
}
