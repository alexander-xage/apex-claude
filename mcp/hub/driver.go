// Package hub manages registered peer Collaboration Agents, persistent peer
// message threads, and long-running official Agent SDK sessions.
package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// Harness identifies an agent runtime supported by the MCP hub.
const (
	HarnessAgy    = "agy"
	HarnessClaude = "claude"
	HarnessCodex  = "codex"
)

// ValidHarness reports whether h is a supported SDK harness name.
func ValidHarness(h string) bool {
	switch h {
	case HarnessAgy, HarnessClaude, HarnessCodex:
		return true
	default:
		return false
	}
}

// SessionSpec describes an SDK-backed long-running Collaboration Agent session.
type SessionSpec struct {
	Agent              string
	Repo               string
	Harness            string
	Model              string
	Effort             string
	SystemInstructions string
}

// Session is a persistent multi-turn conversation with an SDK-backed peer agent.
type Session interface {
	Send(ctx context.Context, prompt string) (string, error)
	Close() error
}

// Driver starts persistent SDK-backed sessions for a harness.
type Driver interface {
	Start(ctx context.Context, spec SessionSpec) (Session, error)
}

// ProcessDriver launches thin official-SDK adapter scripts (Python for
// google-antigravity and claude-agent-sdk; Node for @openai/codex-sdk) speaking
// newline-delimited JSON over stdio.
type ProcessDriver struct {
	DriversDir string
	PythonBin  string
	NodeBin    string
}

// NewProcessDriver creates a ProcessDriver rooted at driversDir.
func NewProcessDriver(driversDir string) *ProcessDriver {
	return &ProcessDriver{
		DriversDir: driversDir,
		PythonBin:  resolvePythonBin(),
		NodeBin:    envOr("APEX_MCP_NODE", "node"),
	}
}

func resolvePythonBin() string {
	if v := strings.TrimSpace(os.Getenv("APEX_MCP_PYTHON")); v != "" {
		return v
	}
	base := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if base == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			base = filepath.Join(home, ".config")
		}
	}
	if base != "" {
		for _, rel := range [][]string{
			{"apex", "mcp", "venv", "bin", "python"},
			{"apex", "mcp", "venv", "Scripts", "python.exe"},
		} {
			cand := filepath.Join(append([]string{base}, rel...)...)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
	}
	return "python3"
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// Start launches the official SDK driver subprocess for spec.Harness and sends
// an initial "init" handshake containing the repo, agent, model, and framing.
func (d *ProcessDriver) Start(ctx context.Context, spec SessionSpec) (Session, error) {
	var bin, script string
	switch spec.Harness {
	case HarnessAgy:
		bin = d.PythonBin
		script = filepath.Join(d.DriversDir, "agy_driver.py")
	case HarnessClaude:
		bin = d.PythonBin
		script = filepath.Join(d.DriversDir, "claude_driver.py")
	case HarnessCodex:
		bin = d.NodeBin
		script = filepath.Join(d.DriversDir, "codex_driver.mjs")
	default:
		return nil, fmt.Errorf("unsupported SDK harness %q (supported: agy, claude, codex)", spec.Harness)
	}
	if _, err := os.Stat(script); err != nil {
		return nil, fmt.Errorf("SDK driver script not found at %s: %w", script, err)
	}

	cmd := exec.Command(bin, script)
	if spec.Repo != "" {
		cmd.Dir = spec.Repo
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	var stderrBuf limitedBuffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s driver (%s): %w", spec.Harness, bin, err)
	}

	ps := &processSession{
		cmd:     cmd,
		stdin:   stdin,
		scanner: bufio.NewScanner(stdout),
		stderr:  &stderrBuf,
	}
	ps.scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	initReq := driverRequest{
		ID:                 "init",
		Type:               "init",
		Agent:              spec.Agent,
		Repo:               spec.Repo,
		Model:              spec.Model,
		Effort:             spec.Effort,
		SystemInstructions: spec.SystemInstructions,
	}
	if _, err := ps.roundTrip(ctx, initReq); err != nil {
		_ = ps.Close()
		return nil, fmt.Errorf("initialize %s SDK session: %w", spec.Harness, err)
	}
	return ps, nil
}

type driverRequest struct {
	ID                 string `json:"id"`
	Type               string `json:"type"` // "init" | "chat" | "close"
	Agent              string `json:"agent,omitempty"`
	Repo               string `json:"repo,omitempty"`
	Model              string `json:"model,omitempty"`
	Effort             string `json:"effort,omitempty"`
	SystemInstructions string `json:"system_instructions,omitempty"`
	Prompt             string `json:"prompt,omitempty"`
}

type driverResponse struct {
	ID    string `json:"id"`
	Reply string `json:"reply,omitempty"`
	Error string `json:"error,omitempty"`
}

type processSession struct {
	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	scanner *bufio.Scanner
	stderr  *limitedBuffer
	seq     atomic.Int64
	closed  bool
}

func (p *processSession) Send(ctx context.Context, prompt string) (string, error) {
	id := fmt.Sprintf("msg-%d", p.seq.Add(1))
	return p.roundTrip(ctx, driverRequest{
		ID:     id,
		Type:   "chat",
		Prompt: prompt,
	})
}

func (p *processSession) roundTrip(ctx context.Context, req driverRequest) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return "", errors.New("session is closed")
	}

	payload, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	if _, err := fmt.Fprintf(p.stdin, "%s\n", payload); err != nil {
		return "", fmt.Errorf("write to driver: %w (stderr: %s)", err, p.stderr.String())
	}

	type scanResult struct {
		line string
		ok   bool
		err  error
	}
	ch := make(chan scanResult, 1)
	go func() {
		ok := p.scanner.Scan()
		ch <- scanResult{line: p.scanner.Text(), ok: ok, err: p.scanner.Err()}
	}()

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-ch:
		if !res.ok {
			if res.err != nil {
				return "", fmt.Errorf("read from driver: %w (stderr: %s)", res.err, p.stderr.String())
			}
			return "", fmt.Errorf("driver exited unexpectedly (stderr: %s)", p.stderr.String())
		}
		var resp driverResponse
		if err := json.Unmarshal([]byte(res.line), &resp); err != nil {
			return "", fmt.Errorf("invalid driver response %q: %w", res.line, err)
		}
		if resp.Error != "" {
			return "", errors.New(resp.Error)
		}
		return resp.Reply, nil
	}
}

func (p *processSession) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	_, _ = fmt.Fprintf(p.stdin, "%s\n", `{"id":"close","type":"close"}`)
	_ = p.stdin.Close()
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	_ = p.cmd.Wait()
	return nil
}

type limitedBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	const max = 8192
	b.buf = append(b.buf, p...)
	if len(b.buf) > max {
		b.buf = b.buf[len(b.buf)-max:]
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}

// buildSystemInstructions assembles framing from AGENTS.md and the agent's SKILL.md
// in repo when present, so an SDK-backed peer starts with its real Apex role card.
func buildSystemInstructions(repo, agent, extra string) string {
	var parts []string
	if repo != "" {
		if b, err := os.ReadFile(filepath.Join(repo, "AGENTS.md")); err == nil && len(b) > 0 {
			parts = append(parts, string(b))
		}
		skillPaths := []string{
			filepath.Join(repo, ".agents", "skills", agent, "SKILL.md"),
			filepath.Join(repo, ".claude", "skills", agent, "SKILL.md"),
		}
		for _, sp := range skillPaths {
			if b, err := os.ReadFile(sp); err == nil && len(b) > 0 {
				parts = append(parts, string(b))
				break
			}
		}
	}
	if strings.TrimSpace(extra) != "" {
		parts = append(parts, strings.TrimSpace(extra))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("You are the %s Collaboration Agent.", agent)
	}
	return strings.Join(parts, "\n\n---\n\n")
}
