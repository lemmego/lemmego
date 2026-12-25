package commands

import (
	"math/rand/v2"

	"github.com/spf13/cobra"
	"lemmego.org/app"
	"lemmego.org/cmder/console"
)

// InspireCommand is a command at its smallest: plain cobra, with console
// for what it prints. console.From(cmd) writes where cobra was told to, in
// colour on a terminal and plain text anywhere else, and has Success, Warn,
// Error, Table, Confirm, Ask, Choose and Progress for a command that does
// more than this one.
var InspireCommand = func(a app.App) *cobra.Command {
	return &cobra.Command{
		Use:   "inspire",
		Short: "Print an inspiring quote",
		Run: func(cmd *cobra.Command, args []string) {
			all := quotes()
			console.From(cmd).Info("%s", all[rand.IntN(len(all))])
		},
	}
}

func quotes() []string {
	return []string{
		"\"It takes courage to grow up and become who you really are.\" — E.E. Cummings",
		"\"Your self-worth is determined by you. You don't have to depend on someone telling you who you are.\" — Beyoncé",
		"\"Nothing is impossible. The word itself says 'I'm possible!'\" — Audrey Hepburn",
		"\"Keep your face always toward the sunshine, and shadows will fall behind you.\" — Walt Whitman",
		"\"Attitude is a little thing that makes a big difference.\" — Winston Churchill",
	}
}
