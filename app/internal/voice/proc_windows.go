//go:build windows

package voice

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// configureProc hides console windows for managed whisper.cpp subprocesses on Windows.
func configureProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}

// terminateProcess terminates a managed whisper.cpp subprocess cleanly on Windows.
func terminateProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}
