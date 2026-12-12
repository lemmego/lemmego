package mcp

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"lemmego.org/app"
)

func clientStoreHandler(app.Context) error { return nil }

// list-routes names the function serving each route, which is what an agent
// looking for "the code behind this URL" needs and the counts alone never
// told it.
func TestListRoutesNamesTheServingFunction(t *testing.T) {
	application := app.Configure(app.WithRoutes([]app.RouteCallback{
		func(a app.App) {
			a.Router().Post("/clients", clientStoreHandler)
		},
	}))

	result, out, err := New(application).listRoutes(context.Background(), nil, listRoutesInput{})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Routes) != 1 || out.Routes[0].Handler != "lemmego.org/mcp.clientStoreHandler" {
		t.Fatalf("routes = %#v, want the handler named", out.Routes)
	}
	body := result.Content[0].(*sdk.TextContent).Text
	if !strings.Contains(body, "→ lemmego.org/mcp.clientStoreHandler") {
		t.Fatalf("tool text does not name the handler:\n%s", body)
	}
}
