//go:build !windows

package cli

import (
	"os/exec"
	"syscall"
)

// shellCommand runs command through sh, as air did, so a build command can
// set variables (CGO_ENABLED=0 go build …) and quote its flags.
func shellCommand(command string) *exec.Cmd { return exec.Command("sh", "-c", command) }

// setProcessGroup puts the process in a group of its own, so the processes
// it starts — go build's compiler and linker — can be signalled with it.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup kills the process and everything in its group.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// interruptProcessGroup asks the process and its group to stop.
func interruptProcessGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
	}
}

// terminateProcessGroup asks the process and its group to terminate.
func terminateProcessGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	}
}
