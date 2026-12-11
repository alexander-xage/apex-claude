//go:build windows

package acp

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

const (
	createNewProcessGroup = 0x00000200
	createNoWindow        = 0x08000000
)

// setProcAttr suppresses flashing console windows for GUI-spawned ACP harnesses and puts each child in its own
// process group.
func setProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNewProcessGroup | createNoWindow,
	}
}

// terminate has no gentle form on Windows; the stdin close before it is the graceful step.
func terminate(p *os.Process) error { return killTree(p) }

func kill(p *os.Process) error { return killTree(p) }

// killTree terminates p and any grandchildren (such as node.exe launched via a .cmd shim), falling back to p.Kill.
func killTree(p *os.Process) error {
	if p == nil {
		return nil
	}
	cmd := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(p.Pid))
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
	if err := cmd.Run(); err != nil {
		return p.Kill()
	}
	return nil
}
