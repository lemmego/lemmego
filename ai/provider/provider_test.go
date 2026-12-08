package provider_test

import (
	"context"
	"testing"

	"lemmego.org/ai"
	aiprovider "lemmego.org/ai/provider"
	"lemmego.org/app"
)

type emptyProvider struct{}

func (emptyProvider) Generate(context.Context, ai.Request) (ai.Response, error) {
	return ai.Response{Content: "ready"}, nil
}
func (emptyProvider) Stream(context.Context, ai.Request, func(string) error) (ai.Response, error) {
	return ai.Response{Content: "ready"}, nil
}

func TestProviderRegistersClientAndLookupHandlesMissingApplication(t *testing.T) {
	if client, ok := aiprovider.Get(nil); ok || client != nil {
		t.Fatalf("Get(nil) = %v, %v", client, ok)
	}
	if _, err := aiprovider.Require(nil); err == nil {
		t.Fatal("Require(nil) succeeded")
	}

	application := app.Configure(app.WithProviders([]app.Provider{&aiprovider.Provider{
		Default: "local", Providers: map[string]ai.Provider{"local": emptyProvider{}}, MaxToolSteps: 3,
	}}))
	if err := application.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Shutdown(context.Background()) })
	client, ok := aiprovider.Get(application)
	if !ok || client == nil || client.MaxToolSteps() != 3 {
		t.Fatalf("registered client = %v, %v", client, ok)
	}
	required, err := aiprovider.Require(application)
	if err != nil || required != client {
		t.Fatalf("Require = %v, %v", required, err)
	}
	response, err := client.Generate(context.Background(), ai.Request{Model: "test"})
	if err != nil || response.Content != "ready" {
		t.Fatalf("registered client call = %+v, %v", response, err)
	}
}

func TestProviderRefusesInvalidConfiguration(t *testing.T) {
	application := app.Configure(app.WithProviders([]app.Provider{&aiprovider.Provider{Default: "missing"}}))
	if err := application.Boot(); err == nil {
		t.Fatal("provider boot succeeded without a registered default")
	}
	if _, ok := aiprovider.Get(application); ok {
		t.Fatal("failed provider boot left an AI client registered")
	}
}

type registeredAgent struct{}

func (registeredAgent) Name() string                                 { return "triage" }
func (registeredAgent) Instructions(context.Context) (string, error) { return "Triage reports", nil }
func (registeredAgent) Model(context.Context) (string, error)        { return "test", nil }

func TestProviderRegistersRuntimeWithAgents(t *testing.T) {
	application := app.Configure(app.WithProviders([]app.Provider{&aiprovider.Provider{
		Default: "local", Providers: map[string]ai.Provider{"local": emptyProvider{}}, Agents: []ai.Agent{registeredAgent{}},
	}}))
	if err := application.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Shutdown(context.Background()) })
	runtime, err := aiprovider.RequireRuntime(application)
	if err != nil {
		t.Fatal(err)
	}
	if agent, ok := runtime.Agent("triage"); !ok || agent.Name() != "triage" {
		t.Fatalf("registered agent = %v, %v", agent, ok)
	}
}
