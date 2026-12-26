//go:build windows

package cli

import (
	"os/exec"
	"strconv"
)

// shellCommand runs command through cmd.exe.
func shellCommand(command string) *exec.Cmd { return exec.Command("cmd", "/C", command) }

// setProcessGroup is a no-op: killProcessGroup ends the tree by pid.
func setProcessGroup(*exec.Cmd) {}

// killProcessGroup ends the process and every process it started.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	}
}

// interruptProcessGroup ends the tree: Windows has no interrupt to send a
// console process from another one.
func interruptProcessGroup(cmd *exec.Cmd) { killProcessGroup(cmd) }

// terminateProcessGroup is a no-op: interruptProcessGroup already ended the
// tree.
func terminateProcessGroup(*exec.Cmd) {}
