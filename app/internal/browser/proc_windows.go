//go:build windows

package browser

import (
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

const (
	winProcessQueryLimitedInformation = 0x1000
	winStillActive                    = 259
)

func configureBrowserProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
}

func processGroupID(pid int) int {
	return pid
}

func killProcessGroup(cmd *exec.Cmd, pgid int) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()

	// Allow brief graceful exit if the driver already sent a protocol-level close command.
	select {
	case <-done:
		return
	case <-time.After(500 * time.Millisecond):
	}

	pid := cmd.Process.Pid
	if pid <= 0 {
		pid = pgid
	}
	if pid > 0 {
		tk := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
		tk.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		_ = tk.Run()
	}
	_ = cmd.Process.Kill()

	select {
	case <-done:
	case <-time.After(4 * time.Second):
	}
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(winProcessQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return err == syscall.ERROR_ACCESS_DENIED
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == winStillActive
}
