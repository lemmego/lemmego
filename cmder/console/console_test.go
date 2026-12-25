package console

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func plain(in string) (*Output, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return New(&out, &errOut, strings.NewReader(in)), &out, &errOut
}

// Off a terminal — CI, a pipe, a test — every line is plain text: no colour
// codes, no symbols that only mean something in colour, and the warnings and
// errors on stderr where a script expects them.
func TestPlainOutputHasNoEscapes(t *testing.T) {
	o, out, errOut := plain("")
	o.Success("Pruned %d drafts", 3)
	o.Info("Nothing else to do")
	o.Line("raw %s", "line")
	o.Warn("%d drafts were skipped", 2)
	o.Error("the database is read-only")

	if got, want := out.String(), "Pruned 3 drafts\nNothing else to do\nraw line\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if got, want := errOut.String(), "warning: 2 drafts were skipped\nerror: the database is read-only\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}

// On a terminal the same lines are coloured, and the colour is reset at the
// end of each so it never bleeds into the shell.
func TestColourOnATerminal(t *testing.T) {
	o, out, errOut := plain("")
	o.color = true
	o.Success("done")
	o.Error("failed")
	if got := out.String(); !strings.Contains(got, "\x1b[32m") || !strings.HasSuffix(got, "\x1b[0m done\n") {
		t.Errorf("stdout = %q, want a green mark and a reset", got)
	}
	if got := errOut.String(); !strings.HasPrefix(got, "\x1b[31m") || !strings.Contains(got, "\x1b[0m") {
		t.Errorf("stderr = %q, want red and a reset", got)
	}
}

// A table pads every column to its widest cell, counting characters rather
// than bytes, and a short row is padded rather than shifting the columns.
func TestTableAlignsColumns(t *testing.T) {
	o, out, _ := plain("")
	o.Table([]string{"ID", "Title"}, [][]string{
		{"1", "Hello"},
		{"12", "Ünïcödé title"},
		{"3"},
	})
	want := "" +
		"ID  Title\n" +
		"--  -------------\n" +
		"1   Hello\n" +
		"12  Ünïcödé title\n" +
		"3\n"
	if got := out.String(); got != want {
		t.Errorf("table =\n%s\nwant\n%s", got, want)
	}
}

// Confirm says no unless the answer is yes, and an input with nothing in it
// — CI, a closed stdin — is no, so a destructive command never proceeds
// because nobody was there to stop it.
func TestConfirmDefaultsToNo(t *testing.T) {
	for input, want := range map[string]bool{
		"y\n": true, "YES\n": true, " yes \n": true,
		"n\n": false, "\n": false, "maybe\n": false, "": false,
	} {
		o, out, _ := plain(input)
		if got := o.Confirm("Delete them for good?"); got != want {
			t.Errorf("Confirm with %q = %v, want %v", input, got, want)
		}
		if !strings.Contains(out.String(), "Delete them for good? [y/N] ") {
			t.Errorf("prompt = %q", out.String())
		}
	}
}

// Ask returns the answer, trimmed, or the fallback for an empty one or none.
func TestAskFallsBack(t *testing.T) {
	o, out, _ := plain("  drafts \n\n")
	if got := o.Ask("Table", "posts"); got != "drafts" {
		t.Errorf("Ask = %q", got)
	}
	if got := o.Ask("Table", "posts"); got != "posts" {
		t.Errorf("Ask on an empty line = %q, want the fallback", got)
	}
	if got := o.Ask("Table", "posts"); got != "posts" {
		t.Errorf("Ask at the end of input = %q, want the fallback", got)
	}
	if !strings.Contains(out.String(), "Table [posts]: ") {
		t.Errorf("prompt = %q", out.String())
	}
}

// Choose lists the options numbered from 1, asks again after an answer that
// is not one of them, and returns the fallback when the input runs out.
func TestChooseAsksUntilTheAnswerIsAnOption(t *testing.T) {
	o, out, _ := plain("7\nsqlite\n2\n")
	if got := o.Choose("Database", []string{"sqlite", "postgres", "mysql"}, 0); got != 1 {
		t.Errorf("Choose = %d, want 1", got)
	}
	for _, line := range []string{"  1) sqlite\n", "  2) postgres\n", "  3) mysql\n", "Database [1]: "} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("output lacks %q:\n%s", line, out.String())
		}
	}
	o, _, _ = plain("")
	if got := o.Choose("Database", []string{"sqlite", "postgres"}, 1); got != 1 {
		t.Errorf("Choose with no input = %d, want the fallback 1", got)
	}
}

// Off a terminal a progress bar is one line at the end, not a redraw per
// step written into a log; on one it redraws in place.
func TestProgress(t *testing.T) {
	o, out, _ := plain("")
	p := o.Progress(4)
	for range 4 {
		p.Advance(1)
	}
	p.Finish()
	if got, want := out.String(), "4/4 done\n"; got != want {
		t.Errorf("plain progress = %q, want %q", got, want)
	}

	o, out, _ = plain("")
	o.tty = true
	p = o.Progress(2)
	p.Advance(1)
	p.Advance(1)
	p.Finish()
	got := out.String()
	if strings.Count(got, "\r") < 2 || !strings.Contains(got, "2/2") || !strings.HasSuffix(got, "\n") {
		t.Errorf("terminal progress = %q, want redraws ending in a newline", got)
	}
}

// From writes where cobra was told to, so a command's output is testable
// with cmd.SetOut and its prompts with cmd.SetIn.
func TestFromUsesTheCommandsStreams(t *testing.T) {
	var out, errOut bytes.Buffer
	cmd := &cobra.Command{Use: "prune", RunE: func(cmd *cobra.Command, _ []string) error {
		o := From(cmd)
		if !o.Confirm("Prune?") {
			return nil
		}
		o.Success("Pruned %d", 2)
		o.Warn("one skipped")
		return nil
	}}
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader("y\n"))
	cmd.SetArgs(nil)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "Prune? [y/N] Pruned 2\n" {
		t.Errorf("stdout = %q", got)
	}
	if got := errOut.String(); got != "warning: one skipped\n" {
		t.Errorf("stderr = %q", got)
	}
}
