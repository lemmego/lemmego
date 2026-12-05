package app

import (
	"testing"

	"github.com/spf13/cobra"
)

func TestHasPreBootCommand(t *testing.T) {
	a := Configure(WithPreBootCommands([]Command{
		func(App) *cobra.Command { return &cobra.Command{Use: "server-init"} },
	})).(*application)
	if !a.hasPreBootCommand([]string{"server-init"}) {
		t.Fatal("expected registered pre-boot command to match")
	}
	if a.hasPreBootCommand([]string{"migrate"}) {
		t.Fatal("unexpected pre-boot command match")
	}
}
