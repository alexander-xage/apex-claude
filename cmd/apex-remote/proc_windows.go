//go:build windows

package main

import (
	"os"
	"os/exec"

	"apex/internal/sandbox"
)

func setProcessGroup(_ *exec.Cmd) {}

func terminateProcessGroup(cmd *exec.Cmd) error {
	return killProcessGroupErr(cmd)
}

func killProcessGroupErr(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}

func signalProcessGroup(cmd *exec.Cmd, sig os.Signal) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if err := cmd.Process.Signal(sig); err == nil {
		return nil
	}
	return cmd.Process.Kill()
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}

func isTokenFileModeSafe(_ os.FileInfo) error {
	return nil
}

func isExecPerm(_ os.FileMode) bool {
	return true
}

func attachJobObject(pid int) (func() error, error) {
	return sandbox.AttachJobObject(pid)
}
