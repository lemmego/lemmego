package app

import (
	"strings"

	"github.com/spf13/cobra"
)

type Command func(a App) *cobra.Command

var rootCmd = &cobra.Command{}

// LookupCommand builds a fresh copy of a's console command named name — the
// first word of its Use, or one of its aliases — from the factory that
// registered it, so its flags start from their defaults. It reports false
// when no command of the application, its bundle's or a provider's,
// answers to name.
//
// The scheduler runs a scheduled command this way, in its own process,
// rather than through the root command, which is not safe to execute twice
// at once.
func LookupCommand(a App, name string) (*cobra.Command, bool) {
	source, ok := a.(interface{ commandFactories() []Command })
	if !ok {
		return nil, false
	}
	for _, factory := range source.commandFactories() {
		if factory == nil {
			continue
		}
		command := factory(a)
		if command == nil {
			continue
		}
		if fields := strings.Fields(command.Use); len(fields) > 0 && fields[0] == name {
			return command, true
		}
		for _, alias := range command.Aliases {
			if alias == name {
				return command, true
			}
		}
	}
	return nil, false
}

func (a *application) commandFactories() []Command { return a.commands }
