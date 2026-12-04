//go:build !windows

package main

import "syscall"

// alive reports whether pid is a running process; EPERM means it runs under another user.
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
