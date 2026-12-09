// Package acp is a pure-Go Agent Client Protocol client: newline-delimited JSON-RPC 2.0 over a child process's
// stdio. It never imports Wails.
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
)

// ErrClosed is returned by calls on a connection whose peer went away or that was closed.
var ErrClosed = errors.New("acp: connection closed")

// JSON-RPC error codes.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// Error is a JSON-RPC error object. A handler that returns one has it sent as is.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string {
	if len(e.Data) > 0 && string(e.Data) != "null" {
		return fmt.Sprintf("%s (code %d): %s", e.Message, e.Code, e.Data)
	}
	return fmt.Sprintf("%s (code %d)", e.Message, e.Code)
}

// RPCHandler serves what the peer sends.
//
// HandleNotification runs on the read goroutine, in wire order, so it must not block: everything a notification
// carries is handled before any message that follows it, including the response to an outstanding Call.
// HandleRequest runs on its own goroutine per request and may block; ctx is cancelled when the connection ends.
type RPCHandler interface {
	HandleNotification(method string, params json.RawMessage)
	HandleRequest(ctx context.Context, method string, params json.RawMessage) (any, error)
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

func (m *message) hasID() bool { return len(m.ID) > 0 && string(m.ID) != "null" }

// Conn is one JSON-RPC 2.0 connection. All methods are safe for concurrent use.
type Conn struct {
	w   io.WriteCloser
	wmu sync.Mutex
	h   RPCHandler

	ctx    context.Context // handed to HandleRequest; cancelled when the connection ends
	cancel context.CancelFunc

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan *message
	closed  bool
	err     error // why the connection ended

	done chan struct{} // closed when the read loop has exited
}

// NewConn starts serving r and w. Reading stops at EOF or a read error.
func NewConn(r io.Reader, w io.WriteCloser, h RPCHandler) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Conn{w: w, h: h, ctx: ctx, cancel: cancel, pending: map[int64]chan *message{}, done: make(chan struct{})}
	go c.readLoop(r)
	return c
}

// Call sends a request and decodes its result into result (which may be nil). It returns an *Error when the peer
// answers with one, ErrClosed when the connection ends first, or ctx's error.
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	c.nextID++
	id := c.nextID
	ch := make(chan *message, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	raw, err := marshalParams(params)
	if err != nil {
		c.drop(id)
		return err
	}
	if err := c.write(&message{JSONRPC: "2.0", ID: json.RawMessage(strconv.FormatInt(id, 10)), Method: method, Params: raw}); err != nil {
		c.drop(id)
		return err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return ErrClosed
		}
		if resp.Error != nil {
			return resp.Error
		}
		if result == nil || len(resp.Result) == 0 {
			return nil
		}
		if err := json.Unmarshal(resp.Result, result); err != nil {
			return fmt.Errorf("acp: decode %s result: %w", method, err)
		}
		return nil
	case <-ctx.Done():
		c.drop(id)
		return ctx.Err()
	}
}

// Notify sends a notification.
func (c *Conn) Notify(method string, params any) error {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return ErrClosed
	}
	raw, err := marshalParams(params)
	if err != nil {
		return err
	}
	return c.write(&message{JSONRPC: "2.0", Method: method, Params: raw})
}

// Close closes the write side, fails every outstanding Call with ErrClosed and stops dispatching to the handler.
// The read loop keeps draining until the peer's EOF; Done reports that.
func (c *Conn) Close() error {
	c.shutdown(ErrClosed)
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.w.Close()
}

// Done is closed once the read loop has exited.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err reports why the connection ended: ErrClosed after Close or a clean EOF, else the read error.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *Conn) drop(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// shutdown marks the connection closed (once), records why, fails pending calls and cancels request handlers.
func (c *Conn) shutdown(why error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.err = why
	pending := c.pending
	c.pending = map[int64]chan *message{}
	c.mu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
	c.cancel()
}

func (c *Conn) write(m *message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("acp: encode %s: %w", m.Method, err)
	}
	b = append(b, '\n')
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if _, err := c.w.Write(b); err != nil {
		return fmt.Errorf("%w: %v", ErrClosed, err)
	}
	return nil
}

func (c *Conn) readLoop(r io.Reader) {
	defer close(c.done)
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := br.ReadBytes('\n') // no token limit: big tool outputs and diffs arrive on one line
		if line = bytes.TrimSpace(line); len(line) > 0 {
			c.dispatch(line)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = ErrClosed
			}
			c.shutdown(err)
			return
		}
	}
}

func (c *Conn) dispatch(line []byte) {
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		return // not JSON-RPC (a stray log line, say): skip it
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	switch {
	case m.Method != "" && m.hasID():
		if closed {
			return
		}
		go c.serve(m)
	case m.Method != "":
		if closed {
			return
		}
		c.h.HandleNotification(m.Method, m.Params)
	case m.hasID():
		id, err := strconv.ParseInt(string(m.ID), 10, 64)
		if err != nil {
			return // we only ever send integer ids
		}
		c.mu.Lock()
		ch, ok := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if ok {
			ch <- &m
		}
	}
}

func (c *Conn) serve(req message) {
	result, err := c.h.HandleRequest(c.ctx, req.Method, req.Params)
	resp := &message{JSONRPC: "2.0", ID: req.ID}
	if err != nil {
		var rpcErr *Error
		if !errors.As(err, &rpcErr) {
			rpcErr = &Error{Code: CodeInternalError, Message: err.Error()}
		}
		resp.Error = rpcErr
	} else {
		raw, merr := json.Marshal(result)
		if merr != nil {
			resp.Error = &Error{Code: CodeInternalError, Message: merr.Error()}
		} else {
			resp.Result = raw
		}
	}
	_ = c.write(resp) // the peer may already be gone; nothing to tell
}

// MethodNotFound is the error for a request method this side does not serve.
func MethodNotFound(method string) *Error {
	return &Error{Code: CodeMethodNotFound, Message: "method not found: " + method}
}

func marshalParams(params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	b, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("acp: encode params: %w", err)
	}
	return b, nil
}
