package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"apex/internal/config"
	"apex/internal/remoteproto"
	"apex/internal/sandbox"
)

const (
	maxACPSessions = 16
	maxACPLineSize = remoteproto.MaxFrameBytes - 4096
)

func resolveACPHarness(raw string) (string, []string, error) {
	switch raw {
	case "claude":
		if _, err := exec.LookPath("claude-agent-acp"); err == nil {
			return "claude-agent-acp", nil, nil
		}
		if _, err := exec.LookPath("claude-code-acp"); err == nil {
			return "claude-code-acp", nil, nil
		}
		return "claude-agent-acp", nil, nil
	case "codex":
		return "codex-acp", nil, nil
	case "agy":
		return "agy", []string{"acp", "--stdio"}, nil
	}
	if raw == "" || len(raw) > 64 {
		return "", nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "invalid harness name")
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		isAlphaNum := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		isExtra := c == '.' || c == '_' || c == '-'
		if i == 0 && !isAlphaNum {
			return "", nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "harness name must be a clean binary name")
		}
		if !isAlphaNum && !isExtra {
			return "", nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "harness name must not contain path separators or shell characters")
		}
	}
	return raw, nil, nil
}

func validSessionID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c <= 0x20 || c >= 0x7f {
			return false
		}
	}
	return true
}

type acpSession struct {
	id         string
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	writeMu    sync.Mutex
	cleanup    func()
	jobCleanup func() error
	stopOnce   sync.Once
	done       chan struct{}
}

func (sess *acpSession) stop() {
	sess.stopOnce.Do(func() {
		_ = sess.stdin.Close()
		_ = terminateProcessGroup(sess.cmd)
		select {
		case <-sess.done:
			return
		case <-time.After(1500 * time.Millisecond):
			killProcessGroup(sess.cmd)
		}
		select {
		case <-sess.done:
		case <-time.After(1500 * time.Millisecond):
		}
	})
}

type acpBridge struct {
	mu       sync.Mutex
	sessions map[string]*acpSession
	closed   bool
	notify   func(method string, params any) error
}

func newACPBridge(notify func(method string, params any) error) *acpBridge {
	return &acpBridge{
		sessions: make(map[string]*acpSession),
		notify:   notify,
	}
}

func (b *acpBridge) start(root string, basePolicy sandbox.Policy, p remoteproto.ACPStartParams) (remoteproto.ACPStartResult, error) {
	if !validSessionID(p.SessionID) {
		return remoteproto.ACPStartResult{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "invalid sessionId")
	}
	binary, defaultArgs, err := resolveACPHarness(p.Harness)
	if err != nil {
		return remoteproto.ACPStartResult{}, err
	}
	launchArgs := p.Args
	if len(launchArgs) == 0 && len(defaultArgs) > 0 {
		launchArgs = defaultArgs
	}
	for _, arg := range launchArgs {
		if strings.IndexByte(arg, 0) >= 0 {
			return remoteproto.ACPStartResult{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "arg contains NUL byte")
		}
	}
	extraEnv, err := filterRequestEnv(p.Env)
	if err != nil {
		return remoteproto.ACPStartResult{}, err
	}
	cwd, err := confinePath(root, p.RelDir)
	if err != nil {
		return remoteproto.ACPStartResult{}, err
	}
	policy, err := tightenSandboxPolicy(root, basePolicy, p.Sandbox)
	if err != nil {
		return remoteproto.ACPStartResult{}, err
	}
	policy.ExtraEnv = extraEnv
	if policy.Mode == config.SandboxWorkspace || policy.Mode == config.SandboxStrict {
		policy.SystemReadOnlyPaths = append(policy.SystemReadOnlyPaths, userLocalBinPaths()...)
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return remoteproto.ACPStartResult{}, remoteproto.NewRPCError(remoteproto.CodeSessionError, "server is shutting down")
	}
	if _, exists := b.sessions[p.SessionID]; exists {
		b.mu.Unlock()
		return remoteproto.ACPStartResult{}, remoteproto.NewRPCError(remoteproto.CodeSessionError, "session already exists")
	}
	if len(b.sessions) >= maxACPSessions {
		b.mu.Unlock()
		return remoteproto.ACPStartResult{}, remoteproto.NewRPCError(remoteproto.CodeLimitExceeded, "maximum concurrent ACP sessions reached")
	}
	// Reserve slot before launching child.
	b.sessions[p.SessionID] = nil
	b.mu.Unlock()

	releaseReservation := func() {
		b.mu.Lock()
		if cur, ok := b.sessions[p.SessionID]; ok && cur == nil {
			delete(b.sessions, p.SessionID)
		}
		b.mu.Unlock()
	}

	prep, err := sandbox.PrepareFor(runtime.GOOS, exec.LookPath, scrubTokenEnv(os.Environ()), policy, binary, launchArgs)
	if err != nil {
		releaseReservation()
		return remoteproto.ACPStartResult{}, remoteproto.NewRPCError(remoteproto.CodeSandboxFailed, err.Error())
	}

	cmd := exec.Command(prep.Command, overrideBwrapChdir(prep, cwd)...)
	cmd.Dir = cwd
	if policy.Mode == "" || policy.Mode == config.SandboxOff {
		cmd.Env = mergeEnv(scrubTokenEnv(prep.Env), extraEnv)
	} else {
		cmd.Env = prep.Env
	}
	setProcessGroup(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		if prep.Cleanup != nil {
			prep.Cleanup()
		}
		releaseReservation()
		return remoteproto.ACPStartResult{}, remoteproto.NewRPCError(remoteproto.CodeInternalError, err.Error())
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		if prep.Cleanup != nil {
			prep.Cleanup()
		}
		releaseReservation()
		return remoteproto.ACPStartResult{}, remoteproto.NewRPCError(remoteproto.CodeInternalError, err.Error())
	}
	stderrBuf := newLimitedBuffer(8192)
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		if prep.Cleanup != nil {
			prep.Cleanup()
		}
		releaseReservation()
		return remoteproto.ACPStartResult{}, remoteproto.NewRPCError(remoteproto.CodeInternalError, err.Error())
	}

	jobCleanup, _ := attachJobObject(cmd.Process.Pid)
	sess := &acpSession{
		id:         p.SessionID,
		cmd:        cmd,
		stdin:      stdin,
		cleanup:    prep.Cleanup,
		jobCleanup: jobCleanup,
		done:       make(chan struct{}),
	}

	b.mu.Lock()
	if b.closed {
		delete(b.sessions, p.SessionID)
		b.mu.Unlock()
		killProcessGroup(cmd)
		_ = cmd.Wait()
		if jobCleanup != nil {
			_ = jobCleanup()
		}
		if prep.Cleanup != nil {
			prep.Cleanup()
		}
		return remoteproto.ACPStartResult{}, remoteproto.NewRPCError(remoteproto.CodeSessionError, "server is shutting down")
	}
	b.sessions[p.SessionID] = sess
	b.mu.Unlock()

	go b.pumpSession(sess, stdout, stderrBuf)

	return remoteproto.ACPStartResult{
		SessionID:      p.SessionID,
		GuestCwd:       cwd,
		SandboxBackend: prep.Backend,
	}, nil
}

func (b *acpBridge) pumpSession(sess *acpSession, stdout io.ReadCloser, stderrBuf *limitedBuffer) {
	defer close(sess.done)

	br := bufio.NewReaderSize(stdout, 64*1024)
	var readErr error
	for {
		line, err := readBoundedLine(br, maxACPLineSize)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				readErr = err
			}
			break
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		if !json.Valid(trimmed) {
			continue
		}
		if b.notify != nil {
			_ = b.notify(remoteproto.MethodACPMsg, remoteproto.ACPMessageNotification{
				SessionID: sess.id,
				Payload:   json.RawMessage(trimmed),
			})
		}
	}
	_ = stdout.Close()

	waitErr := sess.cmd.Wait()
	if sess.jobCleanup != nil {
		_ = sess.jobCleanup()
	}
	if sess.cleanup != nil {
		sess.cleanup()
	}

	b.mu.Lock()
	if cur, ok := b.sessions[sess.id]; ok && cur == sess {
		delete(b.sessions, sess.id)
	}
	b.mu.Unlock()

	exitCode := 0
	errMsg := ""
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
		errMsg = strings.TrimSpace(stderrBuf.String())
		if errMsg == "" {
			errMsg = waitErr.Error()
		}
	} else if readErr != nil {
		errMsg = readErr.Error()
	}

	if b.notify != nil {
		_ = b.notify(remoteproto.MethodACPClose, remoteproto.ACPExitNotification{
			SessionID: sess.id,
			ExitCode:  exitCode,
			Error:     errMsg,
		})
	}
}

func readBoundedLine(r *bufio.Reader, maxLen int) ([]byte, error) {
	var out []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if len(frag) > 0 {
			if len(out)+len(frag) > maxLen {
				return nil, fmt.Errorf("ACP message exceeds %d bytes", maxLen)
			}
			out = append(out, frag...)
		}
		if err != nil {
			if errors.Is(err, io.EOF) && len(out) > 0 {
				return out, nil
			}
			return nil, err
		}
		if !isPrefix {
			return out, nil
		}
	}
}

func (b *acpBridge) send(p remoteproto.ACPSendParams) error {
	if !validSessionID(p.SessionID) {
		return remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "invalid sessionId")
	}
	if len(p.Payload) == 0 {
		return remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "payload is required")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, p.Payload); err != nil {
		return remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "payload must be valid JSON")
	}
	compact.WriteByte('\n')

	b.mu.Lock()
	sess, ok := b.sessions[p.SessionID]
	b.mu.Unlock()
	if !ok || sess == nil {
		return remoteproto.NewRPCError(remoteproto.CodeNotFound, "session not found")
	}

	sess.writeMu.Lock()
	_, err := sess.stdin.Write(compact.Bytes())
	sess.writeMu.Unlock()
	if err != nil {
		return remoteproto.NewRPCError(remoteproto.CodeSessionError, err.Error())
	}
	return nil
}

func (b *acpBridge) stop(sessionID string) error {
	if !validSessionID(sessionID) {
		return remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "invalid sessionId")
	}
	b.mu.Lock()
	sess, ok := b.sessions[sessionID]
	b.mu.Unlock()
	if !ok || sess == nil {
		return remoteproto.NewRPCError(remoteproto.CodeNotFound, "session not found")
	}
	sess.stop()
	return nil
}

func (b *acpBridge) stopAll() {
	b.mu.Lock()
	b.closed = true
	list := make([]*acpSession, 0, len(b.sessions))
	for _, sess := range b.sessions {
		if sess != nil {
			list = append(list, sess)
		}
	}
	b.mu.Unlock()

	var wg sync.WaitGroup
	for _, sess := range list {
		wg.Add(1)
		go func(s *acpSession) {
			defer wg.Done()
			s.stop()
		}(sess)
	}
	wg.Wait()
}
