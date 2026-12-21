package remoteproto

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	maxHeaderLines      = 64
	maxHeaderLineLength = 4096
	maxConcurrentReqs   = 64
)

// ErrConnClosed is returned to pending or new calls after the connection closes.
var ErrConnClosed = errors.New("remoteproto: connection closed")

// RequestHandler handles inbound JSON-RPC requests (messages with an ID and Method).
type RequestHandler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// NotificationHandler handles inbound JSON-RPC notifications (messages with a Method and no ID).
type NotificationHandler func(method string, params json.RawMessage)

// WriteFrame writes a single Content-Length framed payload to w.
func WriteFrame(w io.Writer, payload []byte) error {
	if len(payload) == 0 {
		return errors.New("remoteproto: empty frame payload")
	}
	if len(payload) > MaxFrameBytes {
		return fmt.Errorf("remoteproto: frame size %d exceeds maximum %d", len(payload), MaxFrameBytes)
	}
	var hdr bytes.Buffer
	fmt.Fprintf(&hdr, "Content-Length: %d\r\n\r\n", len(payload))
	if _, err := w.Write(hdr.Bytes()); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

// ReadFrame reads a single Content-Length framed payload from r.
// It rejects missing, duplicate, non-decimal, zero, negative, or oversized lengths
// and bounds header line count and byte length.
func ReadFrame(r *bufio.Reader) ([]byte, error) {
	contentLength := -1
	for i := 0; i < maxHeaderLines; i++ {
		line, err := readHeaderLine(r)
		if err != nil {
			return nil, err
		}
		if line == "" {
			if contentLength <= 0 {
				return nil, errors.New("remoteproto: missing Content-Length header")
			}
			buf := make([]byte, contentLength)
			if _, err := io.ReadFull(r, buf); err != nil {
				return nil, err
			}
			return buf, nil
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			return nil, errors.New("remoteproto: malformed header line")
		}
		name := strings.TrimSpace(line[:colon])
		value := strings.TrimSpace(line[colon+1:])
		if strings.EqualFold(name, "Content-Length") {
			if contentLength >= 0 {
				return nil, errors.New("remoteproto: duplicate Content-Length header")
			}
			n, err := parseStrictContentLength(value)
			if err != nil {
				return nil, err
			}
			contentLength = n
		}
	}
	return nil, errors.New("remoteproto: too many frame headers")
}

func readHeaderLine(r *bufio.Reader) (string, error) {
	var buf []byte
	for {
		part, isPrefix, err := r.ReadLine()
		if err != nil {
			return "", err
		}
		if len(buf)+len(part) > maxHeaderLineLength {
			return "", errors.New("remoteproto: header line exceeds maximum length")
		}
		buf = append(buf, part...)
		if !isPrefix {
			break
		}
	}
	if bytes.IndexByte(buf, '\r') >= 0 {
		return "", errors.New("remoteproto: unexpected carriage return in header")
	}
	return string(buf), nil
}

func parseStrictContentLength(v string) (int, error) {
	if v == "" {
		return 0, errors.New("remoteproto: empty Content-Length")
	}
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return 0, errors.New("remoteproto: invalid Content-Length value")
		}
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, errors.New("remoteproto: Content-Length must be positive")
	}
	if n > MaxFrameBytes {
		return 0, fmt.Errorf("remoteproto: Content-Length %d exceeds maximum %d", n, MaxFrameBytes)
	}
	return n, nil
}

// Conn multiplexes framed JSON-RPC 2.0 messages over an io.Reader/io.WriteCloser pair.
type Conn struct {
	r       *bufio.Reader
	w       io.WriteCloser
	handler RequestHandler

	notifMu      sync.RWMutex
	notifHandler NotificationHandler

	writeMu sync.Mutex

	nextID    atomic.Int64
	pendingMu sync.Mutex
	pending   map[int64]chan Message
	closed    bool

	ctx    context.Context
	cancel context.CancelFunc

	reqSem chan struct{}

	closeOnce sync.Once
	done      chan struct{}
	readErrMu sync.RWMutex
	readErr   error
}

// NewConn constructs a Conn and starts its background read loop.
func NewConn(r io.Reader, w io.WriteCloser, handler RequestHandler) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Conn{
		r:       bufio.NewReaderSize(r, 64*1024),
		w:       w,
		handler: handler,
		pending: make(map[int64]chan Message),
		ctx:     ctx,
		cancel:  cancel,
		reqSem:  make(chan struct{}, maxConcurrentReqs),
		done:    make(chan struct{}),
	}
	go c.readLoop()
	return c
}

// SetNotificationHandler registers a callback invoked sequentially on the read loop
// for inbound JSON-RPC notifications.
func (c *Conn) SetNotificationHandler(fn NotificationHandler) {
	c.notifMu.Lock()
	c.notifHandler = fn
	c.notifMu.Unlock()
}

// Done is closed when the connection read loop exits or Close completes.
func (c *Conn) Done() <-chan struct{} {
	return c.done
}

// Err returns the terminal read error, if any, after Done is closed.
func (c *Conn) Err() error {
	c.readErrMu.RLock()
	defer c.readErrMu.RUnlock()
	return c.readErr
}

// Close closes the underlying writer, cancels active request contexts, and fails pending calls.
func (c *Conn) Close() error {
	var closeErr error
	c.closeOnce.Do(func() {
		c.cancel()
		c.failPending(ErrConnClosed)
		if c.w != nil {
			closeErr = c.w.Close()
		}
	})
	return closeErr
}

// Call sends a JSON-RPC request and waits for its matching response, context cancellation, or close.
func (c *Conn) Call(ctx context.Context, method string, params any, out any) error {
	if method == "" {
		return errors.New("remoteproto: empty method")
	}
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("remoteproto: marshal params for %s: %w", method, err)
		}
		rawParams = b
	}
	id := c.nextID.Add(1)
	ch := make(chan Message, 1)

	c.pendingMu.Lock()
	if c.closed {
		c.pendingMu.Unlock()
		return ErrConnClosed
	}
	c.pending[id] = ch
	c.pendingMu.Unlock()

	msg := Message{
		JSONRPC: "2.0",
		ID:      &id,
		Method:  method,
		Params:  rawParams,
	}
	if err := c.writeMessage(msg); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return ErrConnClosed
		}
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 && string(resp.Result) != "null" {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("remoteproto: unmarshal result for %s: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return ctx.Err()
	case <-c.done:
		return c.closedErr()
	}
}

// Notify sends a JSON-RPC notification (no ID, no response expected).
func (c *Conn) Notify(method string, params any) error {
	if method == "" {
		return errors.New("remoteproto: empty method")
	}
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("remoteproto: marshal notification params for %s: %w", method, err)
		}
		rawParams = b
	}
	return c.writeMessage(Message{
		JSONRPC: "2.0",
		Method:  method,
		Params:  rawParams,
	})
}

func (c *Conn) writeMessage(msg Message) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.w == nil {
		return ErrConnClosed
	}
	return WriteFrame(c.w, payload)
}

func (c *Conn) readLoop() {
	var termErr error
	defer func() {
		if termErr != nil {
			c.readErrMu.Lock()
			c.readErr = termErr
			c.readErrMu.Unlock()
		}
		c.cancel()
		c.failPending(c.closedErr())
		close(c.done)
	}()

	for {
		payload, err := ReadFrame(c.r)
		if err != nil {
			termErr = err
			return
		}
		var msg Message
		if err := json.Unmarshal(payload, &msg); err != nil {
			_ = c.writeMessage(Message{
				JSONRPC: "2.0",
				Error:   NewRPCError(CodeParseError, "invalid JSON payload"),
			})
			continue
		}
		if msg.JSONRPC != "2.0" {
			if msg.ID != nil {
				id := *msg.ID
				_ = c.writeMessage(Message{
					JSONRPC: "2.0",
					ID:      &id,
					Error:   NewRPCError(CodeInvalidRequest, "jsonrpc version must be 2.0"),
				})
			}
			continue
		}

		// Response to an outbound Call.
		if msg.Method == "" && msg.ID != nil {
			id := *msg.ID
			c.pendingMu.Lock()
			ch, ok := c.pending[id]
			if ok {
				delete(c.pending, id)
			}
			c.pendingMu.Unlock()
			if ok {
				ch <- msg
			}
			continue
		}

		// Inbound notification.
		if msg.Method != "" && msg.ID == nil {
			c.notifMu.RLock()
			fn := c.notifHandler
			c.notifMu.RUnlock()
			if fn != nil {
				fn(msg.Method, msg.Params)
			}
			continue
		}

		// Inbound request.
		if msg.Method != "" && msg.ID != nil {
			id := *msg.ID
			select {
			case c.reqSem <- struct{}{}:
				go func(reqID int64, method string, params json.RawMessage) {
					defer func() { <-c.reqSem }()
					c.dispatchRequest(reqID, method, params)
				}(id, msg.Method, msg.Params)
			default:
				_ = c.writeMessage(Message{
					JSONRPC: "2.0",
					ID:      &id,
					Error:   NewRPCError(CodeLimitExceeded, "too many concurrent requests"),
				})
			}
			continue
		}

		// Malformed envelope (neither method nor id).
		_ = c.writeMessage(Message{
			JSONRPC: "2.0",
			Error:   NewRPCError(CodeInvalidRequest, "invalid JSON-RPC envelope"),
		})
	}
}

func (c *Conn) dispatchRequest(id int64, method string, params json.RawMessage) {
	if c.handler == nil {
		_ = c.writeMessage(Message{
			JSONRPC: "2.0",
			ID:      &id,
			Error:   NewRPCError(CodeMethodNotFound, fmt.Sprintf("method not found: %s", method)),
		})
		return
	}
	res, err := c.handler(c.ctx, method, params)
	if err != nil {
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) {
			rpcErr = NewRPCError(CodeInternalError, err.Error())
		}
		_ = c.writeMessage(Message{
			JSONRPC: "2.0",
			ID:      &id,
			Error:   rpcErr,
		})
		return
	}
	var rawResult json.RawMessage
	if res == nil {
		rawResult = json.RawMessage("null")
	} else {
		b, mErr := json.Marshal(res)
		if mErr != nil {
			_ = c.writeMessage(Message{
				JSONRPC: "2.0",
				ID:      &id,
				Error:   NewRPCError(CodeInternalError, fmt.Sprintf("marshal result: %v", mErr)),
			})
			return
		}
		rawResult = b
	}
	_ = c.writeMessage(Message{
		JSONRPC: "2.0",
		ID:      &id,
		Result:  rawResult,
	})
}

func (c *Conn) failPending(_ error) {
	c.pendingMu.Lock()
	c.closed = true
	pending := c.pending
	c.pending = make(map[int64]chan Message)
	c.pendingMu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
}

func (c *Conn) closedErr() error {
	if err := c.Err(); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return ErrConnClosed
}
