package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRunShellCommand_ExecutesInThreadCwdEvenWhenStopped(t *testing.T) {
	dir := t.TempDir()
	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		resolvedDir = dir
	}

	em := &fakeEmitter{}
	th := newThread(em, dir)
	th.branch = func(string) string { return "" }

	cmd := "pwd && echo hello-out && echo hello-err >&2"
	if runtime.GOOS == "windows" {
		cmd = "cd && echo hello-out && echo hello-err 1>&2"
	}

	res, err := th.RunShellCommand(cmd)
	if err != nil {
		t.Fatalf("RunShellCommand: %v", err)
	}
	if !strings.HasPrefix(res.ToolCallID, "shell-") {
		t.Fatalf("ToolCallID = %q, want shell-* prefix", res.ToolCallID)
	}
	if res.Cwd != dir {
		t.Fatalf("Cwd = %q, want %q", res.Cwd, dir)
	}

	waitQueueCond(t, 4*time.Second, "shell command completed", func() bool {
		snap := th.Snapshot()
		for _, ev := range snap.Events {
			if ev.ToolCallID == res.ToolCallID && ev.Status == "completed" {
				return true
			}
		}
		return false
	})

	snap := th.Snapshot()
	if snap.State != StateStopped {
		t.Fatalf("shell command must not mutate thread state; got %s", snap.State)
	}
	if snap.ActiveToolCount != 0 {
		t.Fatalf("shell command must not mutate activeToolCount; got %d", snap.ActiveToolCount)
	}

	var gotText string
	for _, ev := range snap.Events {
		if ev.ToolCallID == res.ToolCallID && ev.Content != nil && len(*ev.Content) > 0 {
			gotText = (*ev.Content)[0].Text
		}
	}
	if !strings.Contains(gotText, resolvedDir) && !strings.Contains(gotText, dir) {
		t.Fatalf("expected shell output to include cwd %q, got:\n%s", resolvedDir, gotText)
	}
	if !strings.Contains(gotText, "hello-out") || !strings.Contains(gotText, "hello-err") {
		t.Fatalf("expected stdout and stderr in output, got:\n%s", gotText)
	}
}

func TestRunShellCommand_NonZeroExitAndCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell exit/cancel check")
	}
	dir := t.TempDir()
	em := &fakeEmitter{}
	th := newThread(em, dir)
	th.branch = func(string) string { return "" }

	resFail, err := th.RunShellCommand("echo boom && exit 7")
	if err != nil {
		t.Fatalf("RunShellCommand fail: %v", err)
	}
	waitQueueCond(t, 4*time.Second, "failing shell command finished", func() bool {
		for _, ev := range th.Snapshot().Events {
			if ev.ToolCallID == resFail.ToolCallID && ev.Status == "failed" {
				return true
			}
		}
		return false
	})
	var failText string
	for _, ev := range th.Snapshot().Events {
		if ev.ToolCallID == resFail.ToolCallID && ev.Content != nil && len(*ev.Content) > 0 {
			failText = (*ev.Content)[0].Text
		}
	}
	if !strings.Contains(failText, "boom") || !strings.Contains(failText, "[exit code 7]") {
		t.Fatalf("expected boom + [exit code 7], got:\n%s", failText)
	}

	// Verify CancelShellCommand kills a running command cleanly.
	resSleep, err := th.RunShellCommand("sleep 30")
	if err != nil {
		t.Fatalf("RunShellCommand sleep: %v", err)
	}
	if err := th.CancelShellCommand(resSleep.ToolCallID); err != nil {
		t.Fatalf("CancelShellCommand: %v", err)
	}
	waitQueueCond(t, 4*time.Second, "cancelled shell command finished", func() bool {
		for _, ev := range th.Snapshot().Events {
			if ev.ToolCallID == resSleep.ToolCallID && ev.Status == "failed" {
				return true
			}
		}
		return false
	})
	var cancelText string
	for _, ev := range th.Snapshot().Events {
		if ev.ToolCallID == resSleep.ToolCallID && ev.Content != nil && len(*ev.Content) > 0 {
			cancelText = (*ev.Content)[0].Text
		}
	}
	if !strings.Contains(cancelText, "[cancelled]") {
		t.Fatalf("expected [cancelled] in output, got:\n%s", cancelText)
	}

	// Empty command and missing dir must error cleanly.
	if _, err := th.RunShellCommand("   "); err == nil {
		t.Fatalf("expected empty command to error")
	}
	missing := filepath.Join(dir, "does-not-exist")
	_ = os.RemoveAll(missing)
	thBad := newThread(em, missing)
	if _, err := thBad.RunShellCommand("echo hi"); err == nil {
		t.Fatalf("expected missing cwd to error")
	}
}
