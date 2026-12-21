package remoteproto

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFrameRoundTripBinaryAndNewlines(t *testing.T) {
	payload := []byte("{\"msg\":\"line1\\nline2\\r\\n\\u0000\\u0007\",\"ok\":true}")
	var buf bytes.Buffer
	if err := WriteFrame(&buf, payload); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	got, err := ReadFrame(bufio.NewReader(&buf))
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch:\ngot:  %q\nwant: %q", got, payload)
	}
}

func TestReadFrameRejectsMalformed(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"missing content-length", "X-Foo: bar\r\n\r\n{}"},
		{"zero length", "Content-Length: 0\r\n\r\n"},
		{"negative length", "Content-Length: -5\r\n\r\n{}"},
		{"plus sign length", "Content-Length: +2\r\n\r\n{}"},
		{"hex length", "Content-Length: 0x10\r\n\r\n{}"},
		{"trailing garbage length", "Content-Length: 2abc\r\n\r\n{}"},
		{"duplicate content-length", "Content-Length: 2\r\nContent-Length: 2\r\n\r\n{}"},
		{"exceeds max frame bytes", fmt.Sprintf("Content-Length: %d\r\n\r\n{}", MaxFrameBytes+1)},
		{"malformed header line", "not-a-header\r\n\r\n{}"},
		{"empty header name", ": 2\r\n\r\n{}"},
		{"oversized header line", "X-Pad: " + strings.Repeat("a", maxHeaderLineLength+10) + "\r\n\r\n{}"},
		{"too many headers", strings.Repeat("X-Foo: 1\r\n", maxHeaderLines+1) + "\r\n{}"},
		{"truncated body", "Content-Length: 10\r\n\r\n{}"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ReadFrame(bufio.NewReader(strings.NewReader(tc.raw)))
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestWriteFrameRejectsEmptyAndOversized(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteFrame(&buf, nil); err == nil {
		t.Fatal("expected error for empty payload")
	}
	if err := WriteFrame(&buf, make([]byte, MaxFrameBytes+1)); err == nil {
		t.Fatal("expected error for oversized payload")
	}
}

func newPipeConnPair(t *testing.T, serverHandler RequestHandler) (client *Conn, server *Conn) {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	server = NewConn(c2sR, s2cW, serverHandler)
	client = NewConn(s2cR, c2sW, nil)
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
		_ = c2sR.Close()
		_ = s2cR.Close()
	})
	return client, server
}

func TestConnConcurrentCallCorrelation(t *testing.T) {
	type echoReq struct {
		N     int `json:"n"`
		Delay int `json:"delay"`
	}
	client, _ := newPipeConnPair(t, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		var req echoReq
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, NewRPCError(CodeInvalidParams, err.Error())
		}
		select {
		case <-time.After(time.Duration(req.Delay) * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return req.N * 2, nil
	})

	const total = 20
	var wg sync.WaitGroup
	errs := make(chan error, total)
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			var got int
			// Reverse delays so responses complete out of order.
			delay := (total - n) % 10
			if err := client.Call(context.Background(), "echo", echoReq{N: n, Delay: delay}, &got); err != nil {
				errs <- fmt.Errorf("call %d: %w", n, err)
				return
			}
			if got != n*2 {
				errs <- fmt.Errorf("call %d: got %d want %d", n, got, n*2)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestConnPreservesRPCError(t *testing.T) {
	client, _ := newPipeConnPair(t, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		return nil, ErrAuthRequired
	})
	var out any
	err := client.Call(context.Background(), MethodPing, nil, &out)
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("expected *RPCError, got %T: %v", err, err)
	}
	if rpcErr.Code != CodeAuthRequired {
		t.Fatalf("got code %d, want %d", rpcErr.Code, CodeAuthRequired)
	}
}

func TestConnSlowHandlerDoesNotBlockPing(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	client, _ := newPipeConnPair(t, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if method == "slow" {
			select {
			case <-release:
				return "done", nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if method == MethodPing {
			return PingResponse{OK: true, Timestamp: "now"}, nil
		}
		return nil, NewRPCError(CodeMethodNotFound, method)
	})

	slowDone := make(chan error, 1)
	go func() {
		var out string
		slowDone <- client.Call(context.Background(), "slow", nil, &out)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var ping PingResponse
	if err := client.Call(ctx, MethodPing, nil, &ping); err != nil {
		t.Fatalf("ping blocked by slow handler: %v", err)
	}
	if !ping.OK {
		t.Fatal("expected ping OK=true")
	}
}

func TestConnNotifyOrdered(t *testing.T) {
	client, server := newPipeConnPair(t, nil)

	const count = 32
	received := make([]int, 0, count)
	done := make(chan struct{})
	client.SetNotificationHandler(func(method string, params json.RawMessage) {
		if method != MethodACPMsg {
			return
		}
		var n int
		if err := json.Unmarshal(params, &n); err == nil {
			received = append(received, n)
			if len(received) == count {
				close(done)
			}
		}
	})

	for i := 0; i < count; i++ {
		if err := server.Notify(MethodACPMsg, i); err != nil {
			t.Fatalf("Notify %d: %v", i, err)
		}
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for notifications, got %d/%d", len(received), count)
	}
	for i := 0; i < count; i++ {
		if received[i] != i {
			t.Fatalf("notification order mismatch at %d: got %d", i, received[i])
		}
	}
}

func TestConnCloseCancelsPendingCalls(t *testing.T) {
	started := make(chan struct{})
	client, _ := newPipeConnPair(t, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})

	errCh := make(chan error, 1)
	go func() {
		var out any
		errCh <- client.Call(context.Background(), "block", nil, &out)
	}()

	<-started
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected error from cancelled pending call")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending call was not cancelled on Close")
	}
}

func TestConnCallContextCancelRemovesPending(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{})

	client, _ := newPipeConnPair(t, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		close(started)
		<-release
		return "late", nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		var out string
		errCh <- client.Call(ctx, "slow", nil, &out)
	}()

	<-started
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled call did not return")
	}

	client.pendingMu.Lock()
	remaining := len(client.pending)
	client.pendingMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected 0 pending entries, got %d", remaining)
	}
}

func TestConnNilHandlerReturnsMethodNotFound(t *testing.T) {
	client, _ := newPipeConnPair(t, nil)
	var out any
	err := client.Call(context.Background(), "nope", nil, &out)
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != CodeMethodNotFound {
		t.Fatalf("expected CodeMethodNotFound, got %v", err)
	}
}
