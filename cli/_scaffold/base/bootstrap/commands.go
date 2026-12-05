package bootstrap

import (
	"github.com/lemmego/lemmego/internal/commands"
	"lemmego.org/api/app"
)

func LoadCommands() []app.Command {
	return []app.Command{
		commands.AppKeyCommand,
		commands.InspireCommand,
	}
}
