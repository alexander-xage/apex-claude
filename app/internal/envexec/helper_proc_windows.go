//go:build windows

package envexec

import "os/exec"

func setHelperSysProcAttr(_ *exec.Cmd) {}

func killHelperProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}
