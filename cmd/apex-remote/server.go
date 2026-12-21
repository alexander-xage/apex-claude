package main

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"apex/internal/config"
	"apex/internal/remoteproto"
	"apex/internal/sandbox"
)

const (
	defaultExecTimeoutMs = 30_000
	maxExecTimeoutMs     = 300_000
	defaultExecMaxBytes  = 1 << 20
	maxExecMaxBytes      = 8 << 20
	maxDaemonConns       = 16
)

// ServerConfig configures a single RPC Server connection.
type ServerConfig struct {
	Root          string
	Policy        sandbox.Policy
	ExpectedToken string
	RequireAuth   bool
}

// Server serves authenticated remoteproto RPC requests for one connection.
type Server struct {
	root          string
	policy        sandbox.Policy
	expectedToken string
	authRequired  bool
	authenticated atomic.Bool

	conn *remoteproto.Conn
	acp  *acpBridge
}

func newServer(cfg ServerConfig) *Server {
	s := &Server{
		root:          cfg.Root,
		policy:        cfg.Policy,
		expectedToken: cfg.ExpectedToken,
		authRequired:  cfg.RequireAuth || cfg.ExpectedToken != "",
	}
	s.acp = newACPBridge(func(method string, params any) error {
		if s.conn == nil {
			return remoteproto.ErrConnClosed
		}
		return s.conn.Notify(method, params)
	})
	return s
}

func (s *Server) attach(r io.Reader, w io.WriteCloser) *remoteproto.Conn {
	s.conn = remoteproto.NewConn(r, w, s.handle)
	return s.conn
}

func (s *Server) cleanup() {
	s.acp.stopAll()
}

func (s *Server) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if method == remoteproto.MethodHello {
		return s.handleHello(params)
	}
	if s.authRequired && !s.authenticated.Load() {
		return nil, remoteproto.ErrAuthRequired
	}
	switch method {
	case remoteproto.MethodPing:
		return remoteproto.PingResponse{
			OK:        true,
			Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		}, nil
	case remoteproto.MethodExec:
		return s.handleExec(ctx, params)
	case remoteproto.MethodFSList:
		return s.handleFSList(ctx, params)
	case remoteproto.MethodFSRead:
		return s.handleFSRead(ctx, params)
	case remoteproto.MethodFSFind:
		return s.handleFSFind(ctx, params)
	case remoteproto.MethodGitStat:
		return s.handleGitStatus(ctx, params)
	case remoteproto.MethodGitBr:
		return s.handleGitBranch(ctx, params)
	case remoteproto.MethodACPStart:
		var p remoteproto.ACPStartParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, err.Error())
		}
		return s.acp.start(s.root, s.policy, p)
	case remoteproto.MethodACPSend:
		var p remoteproto.ACPSendParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, err.Error())
		}
		if err := s.acp.send(p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	case remoteproto.MethodACPStop:
		var p remoteproto.ACPStopParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, err.Error())
		}
		if err := s.acp.stop(p.SessionID); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	case remoteproto.MethodShutdown:
		go func() {
			s.acp.stopAll()
			time.Sleep(25 * time.Millisecond)
			if s.conn != nil {
				_ = s.conn.Close()
			}
		}()
		return map[string]bool{"ok": true}, nil
	default:
		return nil, remoteproto.NewRPCError(remoteproto.CodeMethodNotFound, fmt.Sprintf("unknown method: %s", method))
	}
}

func (s *Server) handleHello(params json.RawMessage) (any, error) {
	var req remoteproto.HelloRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, err.Error())
	}
	if req.ProtocolVersion != remoteproto.ProtocolVersion {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams,
			fmt.Sprintf("unsupported protocol version %d (expected %d)", req.ProtocolVersion, remoteproto.ProtocolVersion))
	}
	if s.authRequired {
		if s.expectedToken == "" {
			return nil, remoteproto.ErrAuthRequired
		}
		if subtle.ConstantTimeCompare([]byte(req.AuthToken), []byte(s.expectedToken)) != 1 {
			return nil, remoteproto.ErrAuthRequired
		}
	}
	s.authenticated.Store(true)

	hostname, _ := os.Hostname()
	var agents []string
	if _, err := exec.LookPath("agy"); err == nil {
		agents = append(agents, "agy")
	}
	if _, err := exec.LookPath("claude-agent-acp"); err == nil {
		agents = append(agents, "claude")
	} else if _, err := exec.LookPath("claude-code-acp"); err == nil {
		agents = append(agents, "claude")
	}
	if _, err := exec.LookPath("codex-acp"); err == nil {
		agents = append(agents, "codex")
	}
	return remoteproto.HelloResponse{
		ProtocolVersion: remoteproto.ProtocolVersion,
		BinaryVersion:   Version,
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		Hostname:        hostname,
		WorkspaceRoot:   s.root,
		SandboxCaps:     sandbox.DetectCapabilities(),
		AvailableAgents: agents,
	}, nil
}

func (s *Server) handleExec(parentCtx context.Context, params json.RawMessage) (any, error) {
	var p remoteproto.ExecParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, err.Error())
	}
	if err := validateCommandName(p.Command); err != nil {
		return nil, err
	}
	extraEnv, err := filterRequestEnv(p.Env)
	if err != nil {
		return nil, err
	}
	cwd, err := confinePath(s.root, p.RelDir)
	if err != nil {
		return nil, err
	}
	policy, err := tightenSandboxPolicy(s.root, s.policy, p.Sandbox)
	if err != nil {
		return nil, err
	}
	policy.ExtraEnv = extraEnv

	timeoutMs := p.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = defaultExecTimeoutMs
	} else if timeoutMs > maxExecTimeoutMs {
		timeoutMs = maxExecTimeoutMs
	}
	maxOut := p.MaxOutputBytes
	if maxOut <= 0 {
		maxOut = defaultExecMaxBytes
	} else if maxOut > maxExecMaxBytes {
		maxOut = maxExecMaxBytes
	}

	prep, err := sandbox.PrepareFor(runtime.GOOS, exec.LookPath, scrubTokenEnv(os.Environ()), policy, p.Command, p.Args)
	if err != nil {
		return nil, remoteproto.NewRPCError(remoteproto.CodeSandboxFailed, err.Error())
	}
	if prep.Cleanup != nil {
		defer prep.Cleanup()
	}

	ctx, cancel := context.WithTimeout(parentCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	cmd := exec.Command(prep.Command, overrideBwrapChdir(prep, cwd)...)
	cmd.Dir = cwd
	if policy.Mode == "" || policy.Mode == config.SandboxOff {
		cmd.Env = mergeEnv(scrubTokenEnv(prep.Env), extraEnv)
	} else {
		cmd.Env = prep.Env
	}
	setProcessGroup(cmd)

	stdout := newLimitedBuffer(maxOut)
	stderr := newLimitedBuffer(maxOut)
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInternalError, err.Error())
	}
	jobCleanup, _ := attachJobObject(cmd.Process.Pid)
	if jobCleanup != nil {
		defer jobCleanup()
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	var waitErr error
	timedOut := false
	select {
	case waitErr = <-waitDone:
	case <-ctx.Done():
		timedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)
		killProcessGroup(cmd)
		waitErr = <-waitDone
	}

	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}

	return remoteproto.ExecResult{
		ExitCode:       exitCode,
		Stdout:         stdout.String(),
		Stderr:         stderr.String(),
		TimedOut:       timedOut,
		SandboxBackend: prep.Backend,
	}, nil
}

func serveDaemonListener(ctx context.Context, ln net.Listener, baseCfg ServerConfig) error {
	sem := make(chan struct{}, maxDaemonConns)
	var wg sync.WaitGroup
	var activeMu sync.Mutex
	active := make(map[net.Conn]struct{})

	go func() {
		<-ctx.Done()
		_ = ln.Close()
		activeMu.Lock()
		for c := range active {
			_ = c.Close()
		}
		activeMu.Unlock()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}
			continue
		}
		select {
		case sem <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		activeMu.Lock()
		active[conn] = struct{}{}
		activeMu.Unlock()

		wg.Add(1)
		go func(c net.Conn) {
			defer func() {
				activeMu.Lock()
				delete(active, c)
				activeMu.Unlock()
				<-sem
				wg.Done()
			}()
			srv := newServer(baseCfg)
			rpcConn := srv.attach(c, c)
			select {
			case <-rpcConn.Done():
			case <-ctx.Done():
				_ = rpcConn.Close()
			}
			srv.cleanup()
		}(conn)
	}
	wg.Wait()
	return nil
}

func listenDaemon(listenAddr, tlsCert, tlsKey, tlsClientCA, token string) (net.Listener, error) {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return nil, fmt.Errorf("invalid --listen address %q: %w", listenAddr, err)
	}
	if port == "" {
		return nil, errors.New("--listen port is required")
	}
	loopback := isLoopbackHost(host)

	anyTLS := tlsCert != "" || tlsKey != "" || tlsClientCA != ""
	if (tlsCert == "") != (tlsKey == "") {
		return nil, errors.New("TLS requires both --tls-cert and --tls-key")
	}
	if tlsClientCA != "" && (tlsCert == "" || tlsKey == "") {
		return nil, errors.New("--tls-client-ca requires --tls-cert and --tls-key")
	}

	if !loopback {
		if !anyTLS {
			return nil, errors.New("refusing non-loopback listener without TLS 1.3 (--tls-cert, --tls-key) and auth token")
		}
		if len(token) < minDaemonTokenLen {
			return nil, fmt.Errorf("refusing non-loopback listener without auth token of at least %d characters", minDaemonTokenLen)
		}
	} else if token != "" && len(token) < minDaemonTokenLen {
		return nil, fmt.Errorf("auth token must be at least %d characters", minDaemonTokenLen)
	}

	if anyTLS {
		tlsCfg, err := loadTLSConfig(tlsCert, tlsKey, tlsClientCA)
		if err != nil {
			return nil, err
		}
		return tls.Listen("tcp", listenAddr, tlsCfg)
	}
	return net.Listen("tcp", listenAddr)
}
