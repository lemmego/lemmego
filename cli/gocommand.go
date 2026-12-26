package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// slowGoCommandAfter is how long a go command whose output is data runs
// before the user is told why it may be slow.
const slowGoCommandAfter = time.Second

// goProgress receives what a go command says on its standard error while
// it runs: "go: downloading …" as it fetches modules.
var goProgress io.Writer = os.Stdout

// runGoCommand runs a go command whose standard output is data — go list's
// JSON — and returns that output alone. What Go says on standard error is
// passed to goProgress as it comes, rather than mixed into the data: after
// the module cache is cleared, go list downloads every module before it
// prints anything, which took over a minute with nothing on the screen.
var runGoCommand = func(dirPath string, command string, args ...string) ([]byte, error) {
	return runStreamingStderr(dirPath, goProgress, slowGoCommandAfter, command, args...)
}

// runStreamingStderr runs command in dirPath and returns its standard
// output. Each line of its standard error is written to progress, indented,
// as it arrives, and a command still running after slowAfter says that Go
// may be downloading modules. A failure carries the standard error.
func runStreamingStderr(dirPath string, progress io.Writer, slowAfter time.Duration, command string, args ...string) ([]byte, error) {
	out := lockedWriter{mu: &sync.Mutex{}, w: progress}
	cmd := exec.Command(command, args...)
	cmd.Dir = dirPath
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	lines := &prefixedLines{w: out, prefix: "  "}
	cmd.Stderr = io.MultiWriter(&stderr, lines)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(slowAfter):
		fmt.Fprintln(out, "  Still resolving Go packages; Go downloads any module missing from its cache first, which can take a minute.")
		err = <-done
	}
	lines.flush()
	if err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return nil, fmt.Errorf("%w: %s", err, message)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}

// prefixedLines writes each complete line it is given to w, prefixed.
type prefixedLines struct {
	w       io.Writer
	prefix  string
	partial []byte
}

func (p *prefixedLines) Write(b []byte) (int, error) {
	p.partial = append(p.partial, b...)
	for {
		i := bytes.IndexByte(p.partial, '\n')
		if i < 0 {
			return len(b), nil
		}
		fmt.Fprintf(p.w, "%s%s\n", p.prefix, p.partial[:i])
		p.partial = p.partial[i+1:]
	}
}

// flush writes a last line that ended without a newline.
func (p *prefixedLines) flush() {
	if len(p.partial) > 0 {
		fmt.Fprintf(p.w, "%s%s\n", p.prefix, p.partial)
		p.partial = nil
	}
}
