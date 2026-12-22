//go:build !windows

package voice

import (
	"os/exec"
	"syscall"
	"time"
)

// configureProc places managed whisper.cpp subprocesses in their own process group
// so Shutdown can clean up the entire process tree with zero orphans.
func configureProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
}

// terminateProcess sends SIGTERM to the subprocess group and escalates to SIGKILL if needed.
func terminateProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	time.AfterFunc(250*time.Millisecond, func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	})
}
