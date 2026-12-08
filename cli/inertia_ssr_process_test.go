package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestInertiaSSRStartRefusesWithoutAProjectOrScript(t *testing.T) {
	chdirForTest(t, t.TempDir())
	if out := captureStdout(t, func() { inertiaSSRStartCmd.Run(inertiaSSRStartCmd, nil) }); !strings.Contains(out, "does not appear to be a Lemmego project") {
		t.Fatalf("start outside a project printed %q", out)
	}

	chdirForTest(t, mcpProject(t))
	if out := captureStdout(t, func() { inertiaSSRStartCmd.Run(inertiaSSRStartCmd, nil) }); !strings.Contains(out, "SSR server script not found") {
		t.Fatalf("start without bootstrap/ssr/ssr.js printed %q", out)
	}
}

func TestInertiaSSRStartLeavesARunningServerAlone(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	writeFixtureFile(t, filepath.Join(root, "bootstrap", "ssr", "ssr.js"), "// renderer\n")
	// This test process stands in for a renderer that is already up.
	writeFixtureFile(t, filepath.Join(root, ssrPidFile), strconv.Itoa(os.Getpid()))

	out := captureStdout(t, func() { inertiaSSRStartCmd.Run(inertiaSSRStartCmd, nil) })
	if !strings.Contains(out, "already running (PID "+strconv.Itoa(os.Getpid())+")") {
		t.Fatalf("start with a live PID file printed %q", out)
	}
	if _, err := os.Stat(filepath.Join(root, ssrPidFile)); err != nil {
		t.Fatalf("start removed the PID file of a running server: %v", err)
	}
}

// startRenderer runs a stand-in for the SSR server and records it in the PID
// file once the script has created "ready", so any signal handling it sets up
// is in place. Its exit is reaped in the background, as a parent shell would,
// so a stopped process does not linger as a zombie that still answers signal 0.
func startRenderer(t *testing.T, script string) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start a stand-in process: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	go func() { _ = cmd.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	for !fileExists("ready") {
		if time.Now().After(deadline) {
			t.Fatal("stand-in process never became ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := os.WriteFile(ssrPidFile, []byte(strconv.Itoa(cmd.Process.Pid)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInertiaSSRStopTerminatesTheRecordedProcess(t *testing.T) {
	for _, test := range []struct {
		name, script, want string
	}{
		{name: "exits on SIGTERM", script: "touch ready; exec sleep 30", want: "SSR server stopped"},
		{name: "ignores SIGTERM", script: "trap '' TERM; touch ready; sleep 30", want: "SSR server killed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			chdirForTest(t, t.TempDir())
			startRenderer(t, test.script)

			out := captureStdout(t, func() { inertiaSSRStopCmd.Run(inertiaSSRStopCmd, nil) })
			if !strings.Contains(out, test.want) {
				t.Fatalf("stop printed %q, want %q", out, test.want)
			}
			if _, err := os.Stat(ssrPidFile); !os.IsNotExist(err) {
				t.Fatalf("stop left the PID file behind: %v", err)
			}
		})
	}
}

func TestInertiaSSRStopWithoutAPIDFile(t *testing.T) {
	chdirForTest(t, t.TempDir())
	if out := captureStdout(t, func() { inertiaSSRStopCmd.Run(inertiaSSRStopCmd, nil) }); !strings.Contains(out, "SSR server is not running") {
		t.Fatalf("stop without a PID file printed %q", out)
	}
}
