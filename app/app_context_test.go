package app

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/spf13/cobra"
	"lemmego.org/config"
)

func namedApplication(name string) *application {
	return Configure(WithConfig(config.M{"app": config.M{"name": name}})).(*application)
}

func TestFromContextFindsOnlyWhatWasPutThere(t *testing.T) {
	first, second := namedApplication("first"), namedApplication("second")

	for _, a := range []*application{first, second} {
		ctx := ContextWithApp(context.Background(), a)
		got, ok := FromContext(ctx)
		if !ok || got != a {
			t.Fatalf("FromContext did not return the application put there")
		}
		cfg, ok := config.FromContext(ctx)
		if !ok || cfg.String("app.name") != a.Config().String("app.name") {
			t.Fatalf("config.FromContext = %q, %v", cfg.String("app.name"), ok)
		}
	}

	if _, ok := FromContext(context.Background()); ok {
		t.Error("FromContext found an application on a bare context")
	}
	if _, ok := FromContext(nil); ok { //nolint:staticcheck // a nil context is tolerated on purpose
		t.Error("FromContext found an application on a nil context")
	}
	if ctx := ContextWithApp(context.Background(), nil); ctx == nil {
		t.Error("ContextWithApp(nil application) lost the context")
	}
}

// A command reads its application's configuration from cmd.Context().
func TestCommandsRunOnAContextCarryingTheirApplication(t *testing.T) {
	previous := rootCmd
	t.Cleanup(func() { rootCmd = previous })

	rootCmd = &cobra.Command{Use: "test"}
	rootCmd.SetArgs([]string{"whoami"})
	rootCmd.SetOut(nopWriter{})
	rootCmd.SetErr(nopWriter{})

	a := namedApplication("console")
	var seen string
	var owner App
	a.commands = []Command{
		func(App) *cobra.Command {
			return &cobra.Command{
				Use: "whoami",
				RunE: func(cmd *cobra.Command, _ []string) error {
					cfg, _ := config.FromContext(cmd.Context())
					seen = cfg.String("app.name")
					owner, _ = FromContext(cmd.Context())
					return nil
				},
			}
		},
	}

	if err := a.registerCommands(); err != nil {
		t.Fatal(err)
	}
	if seen != "console" {
		t.Errorf("the command read app.name = %q from its context", seen)
	}
	if owner != a {
		t.Error("the command's context did not carry its application")
	}
}

// A listener reads the configuration of the application that dispatched the
// event, including through Dispatch, which takes no context.
func TestDispatchedEventsCarryTheApplication(t *testing.T) {
	a := namedApplication("events")
	var seen string
	a.On("probe", func(ctx context.Context, _ any) error {
		cfg, _ := config.FromContext(ctx)
		seen = cfg.String("app.name")
		return nil
	})

	a.Dispatch("probe")

	if seen != "events" {
		t.Errorf("the listener read app.name = %q", seen)
	}
}

// NewContext is how a package wraps a raw request — a mounted dashboard, say
// — and the Context it builds must look like a routed one: the request carries
// the application, and Config is the application's.
func TestNewContextPutsTheApplicationOnTheRequest(t *testing.T) {
	a := namedApplication("wrapped")
	c := NewContext(a, httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))

	if got := c.Config().String("app.name"); got != "wrapped" {
		t.Errorf("c.Config() app.name = %q", got)
	}
	if owner, ok := FromContext(c.Request().Context()); !ok || owner != a {
		t.Error("the wrapped request does not carry its application")
	}

	bare := NewContext(nil, httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if bare.Config() == nil {
		t.Error("Config on a Context without an application is nil")
	}
}
