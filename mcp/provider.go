package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"lemmego.org/app"
	"lemmego.org/db"
	"lemmego.org/session"
)

// Provider registers the `mcp:serve` command on an application.
//
// A command rather than a route, for the reason stdio is the only transport:
// the server talks to one editor over a pipe, and an HTTP endpoint would be an
// unauthenticated connection to the database for anything that could reach it.
//
// It starts after the database connector and the session provider wherever
// it is listed (see Needs), and is usually listed last: a tool reports
// whatever was registered by the time the providers started.
type Provider struct {
	// Options are passed to New when the command runs.
	Options []Option
}

func (p *Provider) Provide(a *app.ProviderContext) error { return nil }

func (p *Provider) AddCommands() []app.Command {
	return []app.Command{
		func(a app.App) *cobra.Command {
			var allowWrites bool
			var moduleRoots []string
			var docsRoots []string
			var maxRows int

			cmd := &cobra.Command{
				Use:   "mcp:serve",
				Short: "Serve this application's state to an AI agent over MCP (stdio)",
				Long: "Serves a Model Context Protocol server on stdin/stdout, exposing this " +
					"application's routes, schema, configuration, migrations, logs and health " +
					"to an AI coding agent.\n\n" +
					"Not meant to be run by hand: an editor starts it. `lemmego mcp:install` " +
					"writes the configuration that makes that happen.",
				RunE: func(cmd *cobra.Command, args []string) error {
					options := append([]Option{}, p.Options...)
					if allowWrites {
						options = append(options, WithWrites())
					}
					if len(moduleRoots) > 0 {
						options = append(options, WithModuleRoots(moduleRoots...))
					}
					if len(docsRoots) > 0 {
						options = append(options, WithDocsRoot(docsRoots...))
					}
					if maxRows > 0 {
						options = append(options, WithMaxRows(maxRows))
					}

					// Nothing may be written to stdout but protocol frames —
					// one stray Println corrupts the stream and the editor
					// reports a server that will not start. Said here because
					// it is the first thing somebody adding a tool gets wrong.
					if allowWrites {
						fmt.Fprintln(os.Stderr, "lemmego mcp: writes are ENABLED; the agent can modify this database")
					}

					// SilenceUsage, because the usual way this command ends
					// is the editor closing the pipe: the SDK reports that as
					// "server is closing: EOF", cobra saw a non-nil error and
					// printed the flag usage, and the operator was shown a
					// usage message for an ordinary shutdown.
					cmd.SilenceUsage = true
					err := New(a, options...).Serve(cmd.Context())
					if err != nil && isDisconnect(err) {
						return nil
					}
					return err
				},
			}

			cmd.Flags().BoolVar(&allowWrites, "allow-writes", false,
				"Let the agent run statements that modify data (off by default)")
			cmd.Flags().StringSliceVar(&moduleRoots, "module-root", nil,
				"Directory to search for module sources; repeatable")
			cmd.Flags().StringSliceVar(&docsRoots, "docs-root", nil,
				"Checkout of the documentation site to search; repeatable")
			cmd.Flags().IntVar(&maxRows, "max-rows", 0,
				"Maximum rows a query may return (default 100)")
			return cmd
		},
	}
}

// isDisconnect reports whether an error is the client having gone away, which
// is how this command normally ends rather than a failure to report.
//
// Matched on the message because the SDK wraps io.EOF rather than returning it,
// so errors.Is(err, io.EOF) does not hold. Narrow strings, so a real transport
// failure is still reported.
func isDisconnect(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
		return true
	}
	message := err.Error()
	return strings.Contains(message, "EOF") || strings.Contains(message, "closed pipe")
}

// Needs orders the server after the database connector and the session
// provider, which its tools report on. Both optional.
func (p *Provider) Needs() []app.Key {
	return []app.Key{app.KeyOf[db.Connection]().Optional(), app.KeyOf[*session.Session]().Optional()}
}
