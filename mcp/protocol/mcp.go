// Package protocol implements an MCP (Model Context Protocol) Streamable HTTP
// and stdio JSON-RPC 2.0 server using only the Go standard library.
package protocol

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

const (
	// ProtocolVersion is the MCP Streamable HTTP protocol version implemented by this server.
	ProtocolVersion = "2025-03-26"
	// SessionHeader is the HTTP header carrying the MCP session identifier.
	SessionHeader = "Mcp-Session-Id"
)

// Tool describes an MCP tool exposed to clients.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ToolHandler executes a tool call with raw JSON arguments and returns a text payload.
type ToolHandler func(ctx context.Context, args json.RawMessage) (string, error)

type registeredTool struct {
	def     Tool
	handler ToolHandler
}

// Server dispatches MCP JSON-RPC 2.0 requests over Streamable HTTP or stdio.
type Server struct {
	name    string
	version string

	mu       sync.RWMutex
	tools    map[string]registeredTool
	order    []string
	sessions map[string]bool
}

// NewServer creates a new MCP server with the given implementation name and version.
func NewServer(name, version string) *Server {
	return &Server{
		name:     name,
		version:  version,
		tools:    make(map[string]registeredTool),
		sessions: make(map[string]bool),
	}
}

// RegisterTool adds a tool to the server.
func (s *Server) RegisterTool(def Tool, handler ToolHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.tools[def.Name]; !exists {
		s.order = append(s.order, def.Name)
	}
	s.tools[def.Name] = registeredTool{def: def, handler: handler}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type callToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type callToolResult struct {
	Content []textContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

// HandleRequest processes one JSON-RPC request. A nil response means the message was a notification.
func (s *Server) HandleRequest(ctx context.Context, raw []byte) ([]byte, bool, error) {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		resp := rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
		}
		b, _ := json.Marshal(resp)
		return b, false, nil
	}
	if req.JSONRPC != "" && req.JSONRPC != "2.0" {
		resp := rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32600, Message: "unsupported jsonrpc version"},
		}
		b, _ := json.Marshal(resp)
		return b, false, nil
	}

	// Notifications have no ID.
	if len(req.ID) == 0 || string(req.ID) == "null" {
		return nil, false, nil
	}

	isInit := req.Method == "initialize"
	var resp rpcResponse
	resp.JSONRPC = "2.0"
	resp.ID = req.ID

	switch req.Method {
	case "initialize":
		resp.Result = map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    s.name,
				"version": s.version,
			},
		}
	case "ping":
		resp.Result = map[string]any{}
	case "tools/list":
		s.mu.RLock()
		list := make([]Tool, 0, len(s.order))
		for _, name := range s.order {
			list = append(list, s.tools[name].def)
		}
		s.mu.RUnlock()
		resp.Result = map[string]any{"tools": list}
	case "tools/call":
		var params callToolParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			resp.Error = &rpcError{Code: -32602, Message: "invalid params: " + err.Error()}
			break
		}
		s.mu.RLock()
		t, ok := s.tools[params.Name]
		s.mu.RUnlock()
		if !ok {
			resp.Error = &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool %q", params.Name)}
			break
		}
		args := params.Arguments
		if len(args) == 0 {
			args = json.RawMessage("{}")
		}
		out, err := t.handler(ctx, args)
		if err != nil {
			resp.Result = callToolResult{
				Content: []textContent{{Type: "text", Text: err.Error()}},
				IsError: true,
			}
		} else {
			resp.Result = callToolResult{
				Content: []textContent{{Type: "text", Text: out}},
			}
		}
	default:
		resp.Error = &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)}
	}

	b, err := json.Marshal(resp)
	return b, isInit, err
}

// ServeHTTP implements the MCP Streamable HTTP endpoint (/mcp).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodDelete:
		if sid := r.Header.Get(SessionHeader); sid != "" {
			s.mu.Lock()
			delete(s.sessions, sid)
			s.mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodGet:
		// Server-initiated SSE streams are not required; report method not allowed cleanly.
		http.Error(w, "GET SSE stream not supported; POST JSON-RPC to this endpoint", http.StatusMethodNotAllowed)
		return
	case http.MethodPost:
		// handled below
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		http.Error(w, "failed to read body: "+err.Error(), http.StatusBadRequest)
		return
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		http.Error(w, "empty request body", http.StatusBadRequest)
		return
	}

	respBytes, isInit, err := s.HandleRequest(r.Context(), []byte(trimmed))
	if err != nil {
		http.Error(w, "internal error: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if respBytes == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if isInit {
		sid := newSessionID()
		s.mu.Lock()
		s.sessions[sid] = true
		s.mu.Unlock()
		w.Header().Set(SessionHeader, sid)
	} else if sid := r.Header.Get(SessionHeader); sid != "" {
		w.Header().Set(SessionHeader, sid)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(respBytes)
}

// ServeStdio serves newline-delimited JSON-RPC over r and w until EOF or context cancellation.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		resp, _, err := s.HandleRequest(ctx, []byte(line))
		if err != nil {
			return err
		}
		if resp == nil {
			continue
		}
		if _, err := fmt.Fprintf(w, "%s\n", resp); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
