// Package console is what a command prints and asks: status lines, tables,
// prompts and progress, over the writers cobra already gives it.
//
//	RunE: func(cmd *cobra.Command, args []string) error {
//	    out := console.From(cmd)
//	    if !out.Confirm("Delete them for good?") {
//	        return nil
//	    }
//	    out.Table([]string{"ID", "Title"}, rows)
//	    out.Success("Pruned %d drafts", n)
//	    return nil
//	}
//
// A command stays a plain cobra command; this only formats. Colour is used
// on a terminal and nowhere else — CI, a pipe and a test get plain text —
// and NO_COLOR turns it off on a terminal too. Prompts read lines, so a
// script can answer them on stdin, and an input with nothing in it answers
// with the default: Confirm's is no, so a destructive command never goes
// ahead because nobody was there to stop it.
//
// Standard library and cobra only.
package console

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
)

const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	red    = "\x1b[31m"
	green  = "\x1b[32m"
	yellow = "\x1b[33m"
)

// Output writes a command's output and reads its answers. One goroutine
// uses it at a time.
type Output struct {
	out, err io.Writer
	in       *bufio.Reader

	// color: escape codes are written. tty: out is a terminal, so a
	// progress bar may redraw in place.
	color bool
	tty   bool
}

// From is the command's Output, over cmd.OutOrStdout, cmd.ErrOrStderr and
// cmd.InOrStdin, so cmd.SetOut and cmd.SetIn reach it in a test.
func From(cmd *cobra.Command) *Output {
	return New(cmd.OutOrStdout(), cmd.ErrOrStderr(), cmd.InOrStdin())
}

// New is an Output over the given streams. Colour and redrawing are on when
// out is a terminal and NO_COLOR is unset.
func New(out, errOut io.Writer, in io.Reader) *Output {
	tty := isTerminal(out)
	return &Output{
		out:   out,
		err:   errOut,
		in:    bufio.NewReader(in),
		tty:   tty,
		color: tty && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb",
	}
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func (o *Output) paint(code, s string) string {
	if !o.color {
		return s
	}
	return code + s + reset
}

// Line writes a line as it is.
func (o *Output) Line(format string, args ...any) {
	fmt.Fprintf(o.out, format+"\n", args...)
}

// Info writes a line of information.
func (o *Output) Info(format string, args ...any) {
	o.Line(format, args...)
}

// Success writes a line saying something worked, marked on a terminal.
func (o *Output) Success(format string, args ...any) {
	if o.color {
		fmt.Fprintf(o.out, o.paint(green, "✓")+" "+format+"\n", args...)
		return
	}
	o.Line(format, args...)
}

// Warn writes "warning: …" to stderr.
func (o *Output) Warn(format string, args ...any) {
	fmt.Fprintf(o.err, o.paint(yellow, "warning:")+" "+format+"\n", args...)
}

// Error writes "error: …" to stderr. It reports; returning an error from
// RunE is still what makes the command exit non-zero.
func (o *Output) Error(format string, args ...any) {
	fmt.Fprintf(o.err, o.paint(red, "error:")+" "+format+"\n", args...)
}

// Table writes rows under headers, each column as wide as its widest cell,
// counted in characters. A row shorter than the headers leaves its last
// columns empty.
func (o *Output) Table(headers []string, rows [][]string) {
	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = utf8.RuneCountInString(h)
	}
	for _, row := range rows {
		for i, cell := range row {
			if i < len(widths) {
				widths[i] = max(widths[i], utf8.RuneCountInString(cell))
			}
		}
	}

	line := func(cells []string, paint string) {
		var b strings.Builder
		last := min(len(cells), len(widths)) - 1
		for i := 0; i <= last; i++ {
			cell := cells[i]
			if i > 0 {
				b.WriteString("  ")
			}
			if paint != "" {
				b.WriteString(o.paint(paint, cell))
			} else {
				b.WriteString(cell)
			}
			if i < last {
				b.WriteString(strings.Repeat(" ", widths[i]-utf8.RuneCountInString(cell)))
			}
		}
		b.WriteByte('\n')
		io.WriteString(o.out, b.String())
	}

	line(headers, bold)
	rules := make([]string, len(widths))
	for i, w := range widths {
		rules[i] = strings.Repeat("-", w)
	}
	line(rules, "")
	for _, row := range rows {
		line(row, "")
	}
}

// readLine reads one answer, trimmed; ok is false at the end of input.
func (o *Output) readLine() (string, bool) {
	text, err := o.in.ReadString('\n')
	if err != nil && text == "" {
		return "", false
	}
	return strings.TrimSpace(text), true
}

// Confirm asks a yes-or-no question and reports a yes. Anything but y or
// yes — an empty line, the end of input — is no.
func (o *Output) Confirm(question string) bool {
	fmt.Fprintf(o.out, "%s [y/N] ", question)
	answer, _ := o.readLine()
	switch strings.ToLower(answer) {
	case "y", "yes":
		return true
	}
	return false
}

// Ask asks for a line of text, and returns fallback for an empty answer or
// none.
func (o *Output) Ask(question, fallback string) string {
	if fallback != "" {
		fmt.Fprintf(o.out, "%s [%s]: ", question, fallback)
	} else {
		fmt.Fprintf(o.out, "%s: ", question)
	}
	answer, ok := o.readLine()
	if !ok || answer == "" {
		return fallback
	}
	return answer
}

// Choose lists options numbered from 1 and returns the index of the one
// chosen, asking again after an answer that is not one of them. An empty
// answer, or the end of input, chooses fallback.
func (o *Output) Choose(question string, options []string, fallback int) int {
	for i, option := range options {
		fmt.Fprintf(o.out, "  %d) %s\n", i+1, option)
	}
	for {
		fmt.Fprintf(o.out, "%s [%d]: ", question, fallback+1)
		answer, ok := o.readLine()
		if !ok || answer == "" {
			return fallback
		}
		if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= len(options) {
			return n - 1
		}
		fmt.Fprintf(o.out, "Choose a number from 1 to %d.\n", len(options))
	}
}

// Progress starts a progress bar for total steps. On a terminal it redraws
// in place; anywhere else it writes one line when it finishes, rather than a
// line per step into a log.
func (o *Output) Progress(total int) *Progress {
	p := &Progress{o: o, total: max(total, 0)}
	p.draw()
	return p
}

// Progress is a bar started by Output.Progress.
type Progress struct {
	o       *Output
	total   int
	done    int
	drawn   string
	stopped bool
}

// Advance moves the bar on by n steps.
func (p *Progress) Advance(n int) {
	p.done = min(p.done+n, p.total)
	p.draw()
}

// Finish completes the bar and ends its line.
func (p *Progress) Finish() {
	if p.stopped {
		return
	}
	p.stopped = true
	if !p.o.tty {
		fmt.Fprintf(p.o.out, "%d/%d done\n", p.done, p.total)
		return
	}
	p.draw()
	io.WriteString(p.o.out, "\n")
}

const barWidth = 28

func (p *Progress) draw() {
	if !p.o.tty {
		return
	}
	filled := barWidth
	percent := 100
	if p.total > 0 {
		filled = barWidth * p.done / p.total
		percent = 100 * p.done / p.total
	}
	line := fmt.Sprintf("[%s%s] %d/%d %3d%%", strings.Repeat("#", filled),
		strings.Repeat("-", barWidth-filled), p.done, p.total, percent)
	if line == p.drawn {
		return
	}
	p.drawn = line
	io.WriteString(p.o.out, "\r"+line)
}
