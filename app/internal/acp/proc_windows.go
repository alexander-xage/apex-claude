//go:build windows

package acp

import (
	"os"
	"os/exec"
)

func setProcAttr(*exec.Cmd) {}

// terminate has no gentle form on Windows; the stdin close before it is the graceful step.
func terminate(p *os.Process) error { return p.Kill() }

func kill(p *os.Process) error { return p.Kill() }
