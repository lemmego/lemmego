// Package provider registers an AI client with a Lemmego application.
package provider

import (
	"errors"

	"lemmego.org/ai"
	"lemmego.org/app"
)

// Provider builds one provider-neutral AI client during application startup.
type Provider struct {
	Default   string
	Providers map[string]ai.Provider
	Agents    []ai.Agent

	// MaxToolSteps raises or lowers the ceiling on a tool loop. Zero keeps
	// ai.MaxToolSteps.
	MaxToolSteps int
}

// Provide validates the registry and publishes its client in the app container.
func (p *Provider) Provide(c *app.ProviderContext) error {
	var options []ai.Option
	if p.MaxToolSteps != 0 {
		options = append(options, ai.WithMaxToolSteps(p.MaxToolSteps))
	}
	client, err := ai.NewClient(p.Default, p.Providers, options...)
	if err != nil {
		return err
	}
	if err := c.Register[*ai.Client](client); err != nil {
		return err
	}
	runtime, err := ai.NewRuntime(client)
	if err != nil {
		return err
	}
	for _, agent := range p.Agents {
		if err := runtime.Register(agent); err != nil {
			return err
		}
	}
	if err := c.Register[*ai.Runtime](runtime); err != nil {
		return err
	}
	return nil
}

// GetRuntime returns the registered application-facing AI runtime.
func GetRuntime(a app.App) (*ai.Runtime, bool) {
	if a == nil {
		return nil, false
	}
	runtime, ok := app.Lookup[*ai.Runtime](a)
	return runtime, ok && runtime != nil
}

// RequireRuntime returns the registered runtime or a descriptive error.
func RequireRuntime(a app.App) (*ai.Runtime, error) {
	runtime, ok := GetRuntime(a)
	if !ok {
		return nil, errors.New("ai: runtime is not registered")
	}
	return runtime, nil
}

// Get returns the configured client when the AI provider is registered.
func Get(a app.App) (*ai.Client, bool) {
	if a == nil {
		return nil, false
	}
	client, ok := app.Lookup[*ai.Client](a)
	if !ok || client == nil {
		return nil, false
	}
	return client, true
}

// Require returns the configured client or a descriptive error.
func Require(a app.App) (*ai.Client, error) {
	client, ok := Get(a)
	if !ok {
		return nil, errors.New("ai: provider is not registered")
	}
	return client, nil
}
