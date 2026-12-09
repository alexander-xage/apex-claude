package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// peer is the far end of a Conn under test: it reads what the Conn writes and writes what the Conn reads.
type peer struct {
	t    *testing.T
	in   *bufio.Reader  // what the Conn wrote
	out  io.WriteCloser // what the Conn will read
	conn *Conn
}

type recorder struct {
	mu     sync.Mutex
	notes  []string
	onReq  func(ctx context.Context, method string, params json.RawMessage) (any, error)
	noteCh chan string
}

func (r *recorder) HandleNotification(method string, params json.RawMessage) {
	r.mu.Lock()
	r.notes = append(r.notes, method+" "+string(params))
	r.mu.Unlock()
	if r.noteCh != nil {
		r.noteCh <- method
	}
}

func (r *recorder) HandleRequest(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if r.onReq != nil {
		return r.onReq(ctx, method, params)
	}
	return nil, MethodNotFound(method)
}

func newPeer(t *testing.T, h RPCHandler) *peer {
	t.Helper()
	connR, peerW := io.Pipe()
	peerR, connW := io.Pipe()
	p := &peer{t: t, in: bufio.NewReader(peerR), out: peerW}
	p.conn = NewConn(connR, connW, h)
	t.Cleanup(func() {
		_ = p.conn.Close()
		_ = peerW.Close()
		_ = peerR.Close()
	})
	return p
}

func (p *peer) read() map[string]any {
	p.t.Helper()
	line, err := p.in.ReadBytes('\n')
	if err != nil {
		p.t.Fatalf("peer read: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil {
		p.t.Fatalf("peer got non-JSON %q: %v", line, err)
	}
	return m
}

func (p *peer) send(s string) {
	p.t.Helper()
	if _, err := io.WriteString(p.out, s+"\n"); err != nil {
		p.t.Fatalf("peer write: %v", err)
	}
}

func TestCallMatchesOutOfOrderResponses(t *testing.T) {
	p := newPeer(t, &recorder{})
	type res struct {
		V string `json:"v"`
	}
	results := make(chan string, 2)
	for _, method := range []string{"a", "b"} {
		go func() {
			var r res
			if err := p.conn.Call(context.Background(), method, map[string]string{"m": method}, &r); err != nil {
				results <- "err:" + err.Error()
				return
			}
			results <- method + "=" + r.V
		}()
	}
	first, second := p.read(), p.read()
	if first["jsonrpc"] != "2.0" || second["jsonrpc"] != "2.0" {
		t.Fatalf("missing jsonrpc 2.0: %v %v", first, second)
	}
	// Answer in reverse order; each call must get its own result.
	for _, m := range []map[string]any{second, first} {
		id, _ := json.Marshal(m["id"])
		p.send(`{"jsonrpc":"2.0","id":` + string(id) + `,"result":{"v":"` + m["method"].(string) + `!"}}`)
	}
	got := map[string]bool{<-results: true, <-results: true}
	if !got["a=a!"] || !got["b=b!"] {
		t.Fatalf("results = %v", got)
	}
}

func TestCallReturnsRPCError(t *testing.T) {
	p := newPeer(t, &recorder{})
	errc := make(chan error, 1)
	go func() { errc <- p.conn.Call(context.Background(), "x", nil, nil) }()
	req := p.read()
	if _, ok := req["params"]; ok {
		t.Fatalf("nil params must be omitted: %v", req)
	}
	p.send(`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"Authentication required"}}`)
	err := <-errc
	var rpcErr *Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != CodeAuthRequired || rpcErr.Message != "Authentication required" {
		t.Fatalf("err = %#v", err)
	}
}

func TestIncomingRequestsAreServedAndAnswered(t *testing.T) {
	rec := &recorder{onReq: func(_ context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "echo":
			return json.RawMessage(params), nil
		case "fail":
			return nil, errors.New("plain failure")
		}
		return nil, MethodNotFound(method)
	}}
	p := newPeer(t, rec)
	p.send(`{"jsonrpc":"2.0","id":"s-1","method":"echo","params":{"k":1}}`)
	resp := p.read()
	if resp["id"] != "s-1" || resp["result"].(map[string]any)["k"] != float64(1) {
		t.Fatalf("echo resp = %v", resp)
	}
	p.send(`{"jsonrpc":"2.0","id":7,"method":"nope"}`)
	resp = p.read()
	if e := resp["error"].(map[string]any); e["code"] != float64(CodeMethodNotFound) || resp["id"] != float64(7) {
		t.Fatalf("unknown method resp = %v", resp)
	}
	p.send(`{"jsonrpc":"2.0","id":8,"method":"fail"}`)
	resp = p.read()
	if e := resp["error"].(map[string]any); e["code"] != float64(CodeInternalError) || e["message"] != "plain failure" {
		t.Fatalf("failing handler resp = %v", resp)
	}
}

func TestNotificationsPrecedeTheResponseThatFollowsThem(t *testing.T) {
	rec := &recorder{}
	p := newPeer(t, rec)
	done := make(chan error, 1)
	go func() { done <- p.conn.Call(context.Background(), "session/prompt", nil, nil) }()
	p.read()
	for i := 0; i < 50; i++ {
		p.send(`{"jsonrpc":"2.0","method":"session/update","params":{"i":` + itoa(i) + `}}`)
	}
	p.send(`{"jsonrpc":"2.0","id":1,"result":{}}`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.notes) != 50 {
		t.Fatalf("got %d notifications before the response, want 50", len(rec.notes))
	}
	for i, n := range rec.notes {
		if n != `session/update {"i":`+itoa(i)+`}` {
			t.Fatalf("notification %d = %q", i, n)
		}
	}
}

func TestBlockingRequestDoesNotStallReader(t *testing.T) {
	release := make(chan struct{})
	rec := &recorder{noteCh: make(chan string, 1), onReq: func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		<-release
		return "ok", nil
	}}
	p := newPeer(t, rec)
	p.send(`{"jsonrpc":"2.0","id":1,"method":"block"}`)
	p.send(`{"jsonrpc":"2.0","method":"after"}`)
	select {
	case m := <-rec.noteCh:
		if m != "after" {
			t.Fatalf("got %q", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("notification stalled behind a blocking request")
	}
	close(release)
	if resp := p.read(); resp["result"] != "ok" {
		t.Fatalf("resp = %v", resp)
	}
}

func TestMalformedLinesAreSkippedAndLongLinesRead(t *testing.T) {
	rec := &recorder{noteCh: make(chan string, 2)}
	p := newPeer(t, rec)
	p.send(`this is a log line, not JSON`)
	p.send(``)
	big := strings.Repeat("y", 300<<10) // well past bufio.Scanner's 64 KiB default
	p.send(`{"jsonrpc":"2.0","method":"big","params":{"s":"` + big + `"}}`)
	select {
	case m := <-rec.noteCh:
		if m != "big" {
			t.Fatalf("got %q", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("long line never arrived")
	}
	rec.mu.Lock()
	n := len(rec.notes[0])
	rec.mu.Unlock()
	if n < 300<<10 {
		t.Fatalf("long notification truncated to %d bytes", n)
	}
}

func TestPeerEOFFailsPendingAndEndsConn(t *testing.T) {
	p := newPeer(t, &recorder{})
	errc := make(chan error, 1)
	go func() { errc <- p.conn.Call(context.Background(), "x", nil, nil) }()
	p.read()
	_ = p.out.Close()
	if err := <-errc; !errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v, want ErrClosed", err)
	}
	select {
	case <-p.conn.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done never closed")
	}
	if err := p.conn.Call(context.Background(), "y", nil, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("call after EOF = %v", err)
	}
	if err := p.conn.Notify("z", nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("notify after EOF = %v", err)
	}
}

func TestCloseFailsPendingAndCancelsRequestHandlers(t *testing.T) {
	handlerDone := make(chan error, 1)
	started := make(chan struct{})
	rec := &recorder{onReq: func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		close(started)
		<-ctx.Done()
		handlerDone <- ctx.Err()
		return nil, ctx.Err()
	}}
	p := newPeer(t, rec)
	p.send(`{"jsonrpc":"2.0","id":1,"method":"block"}`)
	<-started
	errc := make(chan error, 1)
	go func() { errc <- p.conn.Call(context.Background(), "x", nil, nil) }()
	p.read()
	go func() { _, _ = io.Copy(io.Discard, p.in) }() // drain whatever the conn writes while closing
	_ = p.conn.Close()
	if err := <-errc; !errors.Is(err, ErrClosed) {
		t.Fatalf("pending call = %v, want ErrClosed", err)
	}
	select {
	case err := <-handlerDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("handler ctx err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("request handler ctx never cancelled")
	}
}

func TestCallHonoursContext(t *testing.T) {
	p := newPeer(t, &recorder{})
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- p.conn.Call(ctx, "x", nil, nil) }()
	p.read()
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	// A late response for the abandoned id is dropped without harm.
	p.send(`{"jsonrpc":"2.0","id":1,"result":{}}`)
	go func() { _ = p.conn.Call(context.Background(), "y", nil, nil) }()
	if m := p.read(); m["method"] != "y" {
		t.Fatalf("next request = %v", m)
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }
