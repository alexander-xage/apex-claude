package browser

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const (
	servoMaxRPCBytes = 64 << 20 // 64 MiB max frame/message payload
	servoRPCTimeout  = 30 * time.Second
)

// ServoDriverConfig configures a ServoDriver connection to apex-servo-worker.
type ServoDriverConfig struct {
	BinaryPath    string
	SocketPath    string // optional: connect to an existing 0600 Unix domain socket (used in tests)
	StateDir      string
	Profile       string
	CheckOutbound func(tabID, url, method, body string, headers map[string]string) (blocked bool, reason string)
}

type jsonRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type jsonRPCMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *uint64         `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *jsonRPCError) Error() string {
	return fmt.Sprintf("servo rpc error %d: %s", e.Code, e.Message)
}

// ServoDriver drives an out-of-process apex-servo-worker (libservo + SpiderMonkey + WebRender)
// over a 0600 Unix Domain Socket using length-prefixed (uint32 BE) JSON-RPC 2.0 plus a
// lifeline pipe so the worker exits immediately if ApexCode dies.
type ServoDriver struct {
	cfg           ServoDriverConfig
	cmd           *exec.Cmd
	lifelineWrite *os.File
	conn          net.Conn
	sockPath      string
	sockDir       string
	writeMu       sync.Mutex
	mu            sync.Mutex
	pending       map[uint64]chan jsonRPCMessage
	nextID        atomic.Uint64
	events        chan EngineEvent
	closed        atomic.Bool
	done          chan struct{}
}

// NewServoDriver spawns apex-servo-worker (or connects directly to cfg.SocketPath if provided)
// and completes the length-prefixed JSON-RPC 2.0 handshake.
func NewServoDriver(cfg ServoDriverConfig) (*ServoDriver, error) {
	d := &ServoDriver{
		cfg:     cfg,
		pending: make(map[uint64]chan jsonRPCMessage),
		events:  make(chan EngineEvent, 256),
		done:    make(chan struct{}),
	}

	sockPath := cfg.SocketPath
	if sockPath == "" {
		if cfg.BinaryPath == "" {
			return nil, fmt.Errorf("%w: missing apex-servo-worker binary path", ErrEngineUnavailable)
		}
		runDir := ""
		if cfg.StateDir != "" {
			candidate := filepath.Join(cfg.StateDir, "run")
			// macOS limits AF_UNIX sun_path to 104 bytes; fall back to /tmp if StateDir is deep.
			if len(filepath.Join(candidate, "browser-9999999999999999999.sock")) < 100 {
				runDir = candidate
			}
		}
		if runDir == "" {
			tmpDir, err := os.MkdirTemp("/tmp", "apx-sv-*")
			if err != nil {
				return nil, fmt.Errorf("%w: create socket dir: %v", ErrEngineUnavailable, err)
			}
			runDir = tmpDir
		} else if err := os.MkdirAll(runDir, 0o700); err != nil {
			return nil, fmt.Errorf("%w: create socket dir: %v", ErrEngineUnavailable, err)
		}
		d.sockDir = runDir
		sockPath = filepath.Join(runDir, fmt.Sprintf("b-%d.sock", time.Now().UnixNano()))

		lifeR, lifeW, err := os.Pipe()
		if err != nil {
			return nil, fmt.Errorf("%w: create lifeline pipe: %v", ErrEngineUnavailable, err)
		}
		args := []string{"--socket", sockPath, "--lifeline-fd", "3"}
		if cfg.Profile != "" {
			args = append(args, "--profile", cfg.Profile)
		}
		cmd := exec.Command(cfg.BinaryPath, args...)
		cmd.ExtraFiles = []*os.File{lifeR}
		if err := cmd.Start(); err != nil {
			_ = lifeR.Close()
			_ = lifeW.Close()
			return nil, fmt.Errorf("%w: start apex-servo-worker: %v", ErrEngineUnavailable, err)
		}
		_ = lifeR.Close()
		d.cmd = cmd
		d.lifelineWrite = lifeW
		d.sockPath = sockPath

		// Wait up to 10s for the worker socket to appear.
		deadline := time.Now().Add(10 * time.Second)
		var conn net.Conn
		var dialErr error
		for time.Now().Before(deadline) {
			conn, dialErr = net.DialTimeout("unix", sockPath, 500*time.Millisecond)
			if dialErr == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if conn == nil {
			_ = d.Close()
			return nil, fmt.Errorf("%w: connect servo socket %s: %v", ErrEngineUnavailable, sockPath, dialErr)
		}
		d.conn = conn
	} else {
		conn, err := net.DialTimeout("unix", sockPath, 5*time.Second)
		if err != nil {
			return nil, fmt.Errorf("%w: connect servo socket %s: %v", ErrEngineUnavailable, sockPath, err)
		}
		d.conn = conn
		d.sockPath = sockPath
	}

	go d.readLoop()
	return d, nil
}

func (d *ServoDriver) EngineName() string { return "servo" }

func (d *ServoDriver) Events() <-chan EngineEvent { return d.events }

func (d *ServoDriver) call(ctx context.Context, method string, params, out any) error {
	if d.closed.Load() {
		return ErrEngineUnavailable
	}
	id := d.nextID.Add(1)
	ch := make(chan jsonRPCMessage, 1)

	d.mu.Lock()
	d.pending[id] = ch
	d.mu.Unlock()

	defer func() {
		d.mu.Lock()
		delete(d.pending, id)
		d.mu.Unlock()
	}()

	req := jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}

	if err := d.writeFrame(payload); err != nil {
		return fmt.Errorf("%w: servo write: %v", ErrEngineUnavailable, err)
	}

	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), servoRPCTimeout)
		defer cancel()
	}

	select {
	case msg, ok := <-ch:
		if !ok {
			return ErrEngineUnavailable
		}
		if msg.Error != nil {
			return msg.Error
		}
		if out != nil && len(msg.Result) > 0 && string(msg.Result) != "null" {
			if err := json.Unmarshal(msg.Result, out); err != nil {
				return fmt.Errorf("browser: decode servo result for %s: %w", method, err)
			}
		}
		return nil
	case <-d.done:
		return ErrEngineUnavailable
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *ServoDriver) writeFrame(payload []byte) error {
	if len(payload) > servoMaxRPCBytes {
		return fmt.Errorf("frame too large: %d bytes", len(payload))
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	if _, err := d.conn.Write(hdr[:]); err != nil {
		return err
	}
	_, err := d.conn.Write(payload)
	return err
}

func readLengthPrefixedFrame(r io.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > servoMaxRPCBytes {
		return nil, fmt.Errorf("servo frame exceeds max size (%d bytes)", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func writeLengthPrefixedFrame(w io.Writer, payload []byte) error {
	if len(payload) > servoMaxRPCBytes {
		return fmt.Errorf("servo frame exceeds max size (%d bytes)", len(payload))
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func (d *ServoDriver) readLoop() {
	br := bufio.NewReaderSize(d.conn, 64<<10)
	defer func() {
		d.mu.Lock()
		for id, ch := range d.pending {
			close(ch)
			delete(d.pending, id)
		}
		d.mu.Unlock()
		if !d.closed.Load() {
			d.emit(EngineEvent{Kind: "crash", Reason: "servo worker disconnected"})
		}
		close(d.done)
	}()

	for {
		raw, err := readLengthPrefixedFrame(br)
		if err != nil {
			if !errors.Is(err, io.EOF) && !d.closed.Load() {
				d.emit(EngineEvent{Kind: "crash", Reason: err.Error()})
			}
			return
		}
		var msg jsonRPCMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		if msg.ID != nil {
			d.mu.Lock()
			ch := d.pending[*msg.ID]
			d.mu.Unlock()
			if ch != nil {
				select {
				case ch <- msg:
				default:
				}
			}
			continue
		}
		if msg.Method != "" {
			d.handleNotification(msg.Method, msg.Params)
		}
	}
}

func (d *ServoDriver) handleNotification(method string, params json.RawMessage) {
	var ev EngineEvent
	if err := json.Unmarshal(params, &ev); err != nil {
		return
	}
	if ev.Kind == "" {
		switch method {
		case "NavigationCommitted":
			ev.Kind = "navigation"
		case "ConsoleEntry":
			ev.Kind = "console"
		case "NetworkRequestPaused":
			ev.Kind = "network_request"
		case "HumanChallengeDetected":
			ev.Kind = "human_challenge"
		case "FrameReady":
			ev.Kind = "frame"
		default:
			ev.Kind = method
		}
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	if ev.Kind == "network_request" && d.cfg.CheckOutbound != nil && !ev.Blocked {
		if blocked, reason := d.cfg.CheckOutbound(ev.TabID, ev.URL, ev.Method, ev.Body, ev.Headers); blocked {
			ev.Blocked = true
			ev.BlockReason = reason
		}
	}
	d.emit(ev)
}

func (d *ServoDriver) emit(ev EngineEvent) {
	if d.closed.Load() {
		return
	}
	select {
	case d.events <- ev:
	default:
	}
}

func (d *ServoDriver) CreateTab(ctx context.Context, opts TabOptions) (TabHandle, error) {
	var out TabHandle
	if err := d.call(ctx, "tab.create", opts, &out); err != nil {
		return TabHandle{}, err
	}
	if out.ID == "" {
		out.ID = opts.TabID
	}
	return out, nil
}

func (d *ServoDriver) CloseTab(ctx context.Context, tab TabHandle) error {
	return d.call(ctx, "tab.close", map[string]any{"tabId": tab.ID}, nil)
}

func (d *ServoDriver) Navigate(ctx context.Context, tab TabHandle, act NavAction, rawURL string, wait WaitUntil) (CommittedNav, error) {
	var out CommittedNav
	err := d.call(ctx, "tab.navigate", map[string]any{
		"tabId":     tab.ID,
		"action":    act,
		"url":       rawURL,
		"waitUntil": wait,
	}, &out)
	return out, err
}

func (d *ServoDriver) CommittedState(ctx context.Context, tab TabHandle) (FrameOriginState, error) {
	var out FrameOriginState
	err := d.call(ctx, "tab.committedState", map[string]any{"tabId": tab.ID}, &out)
	return out, err
}

func (d *ServoDriver) CaptureDOMAndAX(ctx context.Context, tab TabHandle, opts SnapshotOpts) (RawDOMSnapshot, error) {
	var out RawDOMSnapshot
	err := d.call(ctx, "tab.captureDOMAndAX", map[string]any{
		"tabId":     tab.ID,
		"mode":      opts.Mode,
		"scopeNode": opts.ScopeNode,
		"maxNodes":  opts.MaxNodes,
	}, &out)
	return out, err
}

func (d *ServoDriver) DispatchInput(ctx context.Context, tab TabHandle, ev TrustedInputEvent) error {
	return d.call(ctx, "tab.dispatchInput", map[string]any{
		"tabId": tab.ID,
		"event": ev,
	}, nil)
}

func (d *ServoDriver) FillSecretField(ctx context.Context, tab TabHandle, backendNodeID uint64, secret string, submit bool) error {
	return d.call(ctx, "tab.fillSecretField", map[string]any{
		"tabId":         tab.ID,
		"backendNodeId": backendNodeID,
		"secret":        secret,
		"submit":        submit,
	}, nil)
}

func (d *ServoDriver) EvalJS(ctx context.Context, tab TabHandle, expr string, isolatedWorld bool) (EvalOutcome, error) {
	var out EvalOutcome
	err := d.call(ctx, "tab.evalJS", map[string]any{
		"tabId":         tab.ID,
		"expression":    expr,
		"isolatedWorld": isolatedWorld,
	}, &out)
	return out, err
}

func (d *ServoDriver) ReadFrame(ctx context.Context, tab TabHandle) (FrameBufferView, error) {
	var res struct {
		PNGBase64      string  `json:"pngBase64"`
		PNG            []byte  `json:"png"`
		Width          int     `json:"width"`
		Height         int     `json:"height"`
		DPR            float64 `json:"dpr"`
		Seq            uint64  `json:"seq"`
		SensitiveRects []Rect  `json:"sensitiveRects"`
	}
	if err := d.call(ctx, "tab.readFrame", map[string]any{"tabId": tab.ID}, &res); err != nil {
		return FrameBufferView{}, err
	}
	pngBytes := res.PNG
	if len(pngBytes) == 0 && res.PNGBase64 != "" {
		decoded, err := decodeBase64Flexible(res.PNGBase64)
		if err != nil {
			return FrameBufferView{}, err
		}
		pngBytes = decoded
	}
	return FrameBufferView{
		PNG:            pngBytes,
		Width:          res.Width,
		Height:         res.Height,
		DPR:            res.DPR,
		Seq:            res.Seq,
		SensitiveRects: res.SensitiveRects,
	}, nil
}

// ReadLiveFrame fetches a fast JPEG (or PNG fallback) viewport frame from apex-servo-worker,
// short-circuiting with zero allocation when the worker reports unchanged for lastSeq.
func (d *ServoDriver) ReadLiveFrame(ctx context.Context, tab TabHandle, lastSeq uint64, quality int) (LiveFrame, error) {
	if quality <= 0 || quality > 100 {
		quality = 75
	}
	var res struct {
		Unchanged  bool    `json:"unchanged"`
		Format     string  `json:"format"`
		JPEGBase64 string  `json:"jpegBase64"`
		PNGBase64  string  `json:"pngBase64"`
		Width      int     `json:"width"`
		Height     int     `json:"height"`
		DPR        float64 `json:"dpr"`
		Seq        uint64  `json:"seq"`
	}
	if err := d.call(ctx, "tab.readFrame", map[string]any{
		"tabId":        tab.ID,
		"format":       "jpeg",
		"quality":      quality,
		"lastSeq":      lastSeq,
		"includeRects": false,
	}, &res); err != nil {
		return LiveFrame{}, err
	}
	format := res.Format
	if format == "" {
		format = "jpeg"
	}
	if res.Unchanged {
		return LiveFrame{
			Format:    format,
			Width:     res.Width,
			Height:    res.Height,
			DPR:       res.DPR,
			Seq:       res.Seq,
			Unchanged: true,
		}, nil
	}
	var data []byte
	var err error
	if format == "png" || (res.JPEGBase64 == "" && res.PNGBase64 != "") {
		format = "png"
		if res.PNGBase64 != "" {
			data, err = decodeBase64Flexible(res.PNGBase64)
		}
	} else if res.JPEGBase64 != "" {
		format = "jpeg"
		data, err = decodeBase64Flexible(res.JPEGBase64)
	}
	if err != nil {
		return LiveFrame{}, err
	}
	return LiveFrame{
		Data:   data,
		Format: format,
		Width:  res.Width,
		Height: res.Height,
		DPR:    res.DPR,
		Seq:    res.Seq,
	}, nil
}

// ResizeViewport notifies apex-servo-worker to resize the tab's live rendering viewport.
func (d *ServoDriver) ResizeViewport(ctx context.Context, tab TabHandle, width, height int) error {
	return d.call(ctx, "tab.resize", map[string]any{
		"tabId":  tab.ID,
		"width":  width,
		"height": height,
	}, nil)
}

func (d *ServoDriver) SetNativeWindowVisible(ctx context.Context, tab TabHandle, visible bool) error {
	return d.call(ctx, "tab.setNativeWindowVisible", map[string]any{
		"tabId":   tab.ID,
		"visible": visible,
	}, nil)
}

func (d *ServoDriver) ConfigureNetwork(ctx context.Context, tab TabHandle, rules NetworkPolicy) error {
	return d.call(ctx, "tab.configureNetwork", map[string]any{
		"tabId": tab.ID,
		"rules": rules,
	}, nil)
}

func (d *ServoDriver) Close() error {
	if !d.closed.CompareAndSwap(false, true) {
		return nil
	}
	if d.conn != nil {
		_ = d.conn.Close()
	}
	if d.lifelineWrite != nil {
		_ = d.lifelineWrite.Close()
	}
	if d.cmd != nil && d.cmd.Process != nil {
		done := make(chan struct{})
		go func() {
			_ = d.cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = d.cmd.Process.Kill()
			<-done
		}
	}
	if d.sockDir != "" && d.sockPath != "" {
		_ = os.Remove(d.sockPath)
	}
	select {
	case <-d.done:
	case <-time.After(time.Second):
	}
	close(d.events)
	return nil
}
