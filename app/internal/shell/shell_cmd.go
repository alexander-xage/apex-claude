package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	// maxShellOutputBytes caps captured combined stdout+stderr for one inline `!` shell command.
	maxShellOutputBytes = 256 << 10
)

// shellCommandTimeout bounds how long a single inline `!` shell command may run before being killed.
var shellCommandTimeout = 2 * time.Minute

// ShellCommandResult identifies a started user-initiated `!` shell command block in the thread stream.
type ShellCommandResult struct {
	ToolCallID string `json:"toolCallId"`
	Cwd        string `json:"cwd"`
}

// limitedBuffer captures up to limit bytes safely across stdout/stderr writers without unbounded growth.
type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		return len(p), nil
	}
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:rem])
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *limitedBuffer) Result() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String(), b.truncated
}

// resolveShellCommand selects the user's interactive shell executable and argument vector for command.
func resolveShellCommand(command string) (string, []string) {
	if runtime.GOOS == "windows" {
		if comspec := strings.TrimSpace(os.Getenv("ComSpec")); comspec != "" {
			return comspec, []string{"/C", command}
		}
		return "cmd.exe", []string{"/C", command}
	}
	if sh := strings.TrimSpace(os.Getenv("SHELL")); sh != "" {
		if info, err := os.Stat(sh); err == nil && !info.IsDir() {
			return sh, []string{"-c", command}
		}
	}
	return "/bin/sh", []string{"-c", command}
}

// RunShellCommand executes a user-initiated `!` shell command in the thread's current working directory
// (matching the cwd displayed in the bottom status bar) without altering ACP run state or activeTools.
// Command progress and combined output are emitted directly into the thread stream as an expanded shell block.
func (t *thread) RunShellCommand(command string) (ShellCommandResult, error) {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return ShellCommandResult{}, errors.New("shell command is empty")
	}

	var (
		toolCallID string
		cwd        string
		err        error
		ctx        context.Context
		cancel     context.CancelFunc
	)

	t.update(func() []SessionEvent {
		if t.closed {
			err = ErrThreadClosed
			return nil
		}
		if t.archived {
			err = ErrThreadArchived
			return nil
		}
		cwd = strings.TrimSpace(t.cwd)
		if cwd == "" {
			cwd = strings.TrimSpace(t.dir)
		}
		if cwd == "" {
			err = errors.New("thread has no working directory")
			return nil
		}
		info, statErr := os.Stat(cwd)
		if statErr != nil || !info.IsDir() {
			err = fmt.Errorf("working directory %q is not accessible", cwd)
			return nil
		}

		t.shellCmdSeq++
		toolCallID = fmt.Sprintf("shell-%d", t.shellCmdSeq)
		ctx, cancel = context.WithTimeout(context.Background(), shellCommandTimeout)
		if t.shellCancels == nil {
			t.shellCancels = map[string]context.CancelFunc{}
		}
		t.shellCancels[toolCallID] = cancel

		return []SessionEvent{{
			Kind:       EvToolCall,
			ToolCallID: toolCallID,
			Title:      "! " + trimmed,
			ToolKind:   "shell",
			Status:     "in_progress",
		}}
	})
	if err != nil {
		return ShellCommandResult{}, err
	}

	go t.execShellCommand(ctx, cancel, toolCallID, trimmed, cwd)
	return ShellCommandResult{ToolCallID: toolCallID, Cwd: cwd}, nil
}

func (t *thread) execShellCommand(ctx context.Context, cancel context.CancelFunc, toolCallID, command, cwd string) {
	defer func() {
		cancel()
		t.mu.Lock()
		delete(t.shellCancels, toolCallID)
		t.mu.Unlock()
	}()

	bin, args := resolveShellCommand(command)
	cmd := exec.Command(bin, args...)
	cmd.Dir = cwd
	configureShellCmd(cmd)

	out := &limitedBuffer{limit: maxShellOutputBytes}
	cmd.Stdout = out
	cmd.Stderr = out

	status := "completed"
	var footer string

	if startErr := cmd.Start(); startErr != nil {
		status = "failed"
		footer = fmt.Sprintf("[failed to start shell: %v]", startErr)
	} else {
		waitDone := make(chan error, 1)
		go func() {
			waitDone <- cmd.Wait()
		}()
		var waitErr error
		select {
		case waitErr = <-waitDone:
		case <-ctx.Done():
			killShellCmd(cmd)
			waitErr = <-waitDone
		}

		if ctx.Err() == context.DeadlineExceeded {
			status = "failed"
			footer = fmt.Sprintf("[timed out after %s]", shellCommandTimeout)
		} else if ctx.Err() == context.Canceled {
			status = "failed"
			footer = "[cancelled]"
		} else if waitErr != nil {
			status = "failed"
			var exitErr *exec.ExitError
			if errors.As(waitErr, &exitErr) {
				footer = fmt.Sprintf("[exit code %d]", exitErr.ExitCode())
			} else {
				footer = fmt.Sprintf("[error: %v]", waitErr)
			}
		}
	}

	text, truncated := out.Result()
	text = strings.TrimRight(text, "\r\n")
	if truncated {
		if text != "" {
			text += "\n"
		}
		text += fmt.Sprintf("[output truncated at %d KiB]", maxShellOutputBytes>>10)
	}
	if footer != "" {
		if text != "" {
			text += "\n"
		}
		text += footer
	}
	if text == "" {
		text = "(no output)"
	}

	var refreshedBranch string
	if t.branch != nil && cwd != "" {
		refreshedBranch = t.branch(cwd)
	}

	content := []ToolContent{{Type: "text", Text: text}}
	t.update(func() []SessionEvent {
		if t.closed {
			return nil
		}
		evs := []SessionEvent{{
			Kind:       EvToolUpdate,
			ToolCallID: toolCallID,
			Title:      "! " + command,
			ToolKind:   "shell",
			Status:     status,
			Content:    &content,
		}}
		if refreshedBranch != "" && refreshedBranch != t.branchName {
			t.branchName = refreshedBranch
			evs = append(evs, t.stateEventLocked())
		}
		return evs
	})
}

// CancelShellCommand aborts one running inline `!` shell command (or all running shell commands when toolCallID == "").
func (t *thread) CancelShellCommand(toolCallID string) error {
	var cancels []context.CancelFunc
	t.mu.Lock()
	if toolCallID == "" {
		for id, fn := range t.shellCancels {
			cancels = append(cancels, fn)
			delete(t.shellCancels, id)
		}
	} else if fn, ok := t.shellCancels[toolCallID]; ok {
		cancels = append(cancels, fn)
		delete(t.shellCancels, toolCallID)
	}
	t.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	return nil
}

func (t *thread) cancelAllShellCommands() {
	_ = t.CancelShellCommand("")
}
