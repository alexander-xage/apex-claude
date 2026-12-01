package protocol

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func doHTTP(srv http.Handler, method, body, sid string) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, "/mcp", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, "/mcp", nil)
	}
	if sid != "" {
		r.Header.Set(SessionHeader, sid)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	return rec
}

func TestStreamableHTTPInitializeAndTools(t *testing.T) {
	srv := NewServer("apex-mcp-test", "0.1.0")
	srv.RegisterTool(Tool{
		Name:        "echo",
		Description: "Echo input text.",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, args json.RawMessage) (string, error) {
		var in struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return "", err
		}
		if in.Text == "fail" {
			return "", errors.New("boom")
		}
		return "echo:" + in.Text, nil
	})

	// 1. initialize
	rec := doHTTP(srv, http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize status = %d, want 200", rec.Code)
	}
	sid := rec.Header().Get(SessionHeader)
	if sid == "" {
		t.Fatalf("expected %s header on initialize", SessionHeader)
	}

	// 2. notification -> 202 Accepted
	notifRec := doHTTP(srv, http.MethodPost, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, sid)
	if notifRec.Code != http.StatusAccepted {
		t.Fatalf("notification status = %d, want 202", notifRec.Code)
	}

	// 3. tools/list
	listRec := doHTTP(srv, http.MethodPost, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, sid)
	var listBody struct {
		Result struct {
			Tools []Tool `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listBody); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if len(listBody.Result.Tools) != 1 || listBody.Result.Tools[0].Name != "echo" {
		t.Fatalf("unexpected tools: %+v", listBody.Result.Tools)
	}

	// 4. tools/call ok
	callRec := doHTTP(srv, http.MethodPost, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`, sid)
	var callBody struct {
		Result callToolResult `json:"result"`
	}
	if err := json.Unmarshal(callRec.Body.Bytes(), &callBody); err != nil {
		t.Fatalf("decode tools/call: %v", err)
	}
	if callBody.Result.IsError || len(callBody.Result.Content) != 1 || callBody.Result.Content[0].Text != "echo:hi" {
		t.Fatalf("unexpected call result: %+v", callBody.Result)
	}

	// 5. tools/call error
	errRec := doHTTP(srv, http.MethodPost, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"echo","arguments":{"text":"fail"}}}`, sid)
	var errBody struct {
		Result callToolResult `json:"result"`
	}
	if err := json.Unmarshal(errRec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("decode error result: %v", err)
	}
	if !errBody.Result.IsError || errBody.Result.Content[0].Text != "boom" {
		t.Fatalf("expected isError boom, got %+v", errBody.Result)
	}

	// 6. DELETE closes session
	delRec := doHTTP(srv, http.MethodDelete, "", sid)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", delRec.Code)
	}
}

func TestServeStdio(t *testing.T) {
	srv := NewServer("apex-mcp-test", "0.1.0")
	in := strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}\n{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n")
	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), in, &out); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 response line, got %d: %q", len(lines), out.String())
	}
	if !strings.Contains(lines[0], `"id":1`) {
		t.Fatalf("unexpected stdio output: %s", lines[0])
	}
}
