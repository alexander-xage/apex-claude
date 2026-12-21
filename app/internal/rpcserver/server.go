package rpcserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"path"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	maxRPCBodyBytes = 16 << 20 // 16 MiB
	maxWSMsgBytes   = 4096
	eventBufferSize = 256
	wsWriteTimeout  = 5 * time.Second
	shutdownTimeout = 5 * time.Second
)

// blockedServiceMethods lists internal/lifecycle methods that must never be
// callable over the loopback RPC endpoint.
var blockedServiceMethods = map[string]struct{}{
	"ServiceStartup":  {},
	"ServiceShutdown": {},
	"SetMCPStore":     {},
	"SetStateStore":   {},
	"SetFolderPicker": {},
}

var errorType = reflect.TypeOf((*error)(nil)).Elem()

type registeredMethod struct {
	receiver reflect.Value
	fn       reflect.Value
	inTypes  []reflect.Type
	outKind  returnKind
}

type returnKind uint8

const (
	returnVoid returnKind = iota
	returnValue
	returnError
	returnValueError
)

type rpcRequest struct {
	Method string            `json:"method"`
	Args   []json.RawMessage `json:"args"`
}

type rpcResponse struct {
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

type eventEnvelope struct {
	Event string `json:"event"`
	Data  any    `json:"data"`
}

type wsClient struct {
	conn      *websocket.Conn
	ch        chan []byte
	done      chan struct{}
	closeOnce sync.Once
}

func (c *wsClient) signalClose() {
	c.closeOnce.Do(func() {
		close(c.done)
	})
}

// Server serves the embedded frontend assets, an authenticated loopback JSON
// RPC endpoint (POST /rpc), and an authenticated WebSocket event stream
// (GET /events) for ApexCode desktop shell windows.
type Server struct {
	assets     fs.FS
	listener   net.Listener
	httpServer *http.Server

	port       int
	host       string
	origin     string
	wsURL      string
	token      string
	tokenBytes []byte

	mu      sync.RWMutex
	methods map[string]registeredMethod

	clientsMu sync.RWMutex
	clients   map[*wsClient]struct{}
	closed    bool

	closeOnce sync.Once
	closeErr  error
	wg        sync.WaitGroup
}

// New generates a 256-bit session token, binds an ephemeral loopback-only TCP
// listener on 127.0.0.1:0, and begins serving immediately.
func New(assets fs.FS) (*Server, error) {
	if assets == nil {
		return nil, errors.New("rpcserver: assets fs must not be nil")
	}

	var rawToken [32]byte
	if _, err := rand.Read(rawToken[:]); err != nil {
		return nil, fmt.Errorf("rpcserver: generate session token: %w", err)
	}
	token := hex.EncodeToString(rawToken[:])

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("rpcserver: listen loopback: %w", err)
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return nil, fmt.Errorf("rpcserver: unexpected listener addr type %T", ln.Addr())
	}

	port := tcpAddr.Port
	host := fmt.Sprintf("127.0.0.1:%d", port)
	s := &Server{
		assets:     assets,
		listener:   ln,
		port:       port,
		host:       host,
		origin:     "http://" + host,
		wsURL:      "ws://" + host + "/events",
		token:      token,
		tokenBytes: []byte(token),
		methods:    make(map[string]registeredMethod),
		clients:    make(map[*wsClient]struct{}),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/rpc", s.handleRPC)
	mux.HandleFunc("/events", s.handleEvents)
	mux.HandleFunc("/", s.handleStatic)

	s.httpServer = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if err := s.httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			// Listener closed externally; nothing else to do.
			_ = err
		}
	}()

	return s, nil
}

// URL returns the base loopback HTTP URL (e.g. "http://127.0.0.1:54321").
func (s *Server) URL() string {
	return s.origin
}

// Port returns the ephemeral loopback TCP port bound by the server.
// Embedded browser tabs must block loopback requests to this port.
func (s *Server) Port() int {
	return s.port
}

// RegisterService registers exported RPC methods of svc under fqn + "." + MethodName.
// Supported return signatures are (), (T), (error), and (T, error).
// Internal lifecycle methods and methods taking non-JSON-serializable parameters
// (func, chan, unsafe.Pointer, non-empty interface) are skipped.
func (s *Server) RegisterService(fqn string, svc any) error {
	fqn = strings.TrimSpace(fqn)
	if fqn == "" {
		return errors.New("rpcserver: service fqn must not be empty")
	}
	if svc == nil {
		return fmt.Errorf("rpcserver: service %q must not be nil", fqn)
	}

	rv := reflect.ValueOf(svc)
	rt := rv.Type()
	if rt.Kind() != reflect.Pointer && rt.Kind() != reflect.Struct {
		return fmt.Errorf("rpcserver: service %q must be struct or pointer to struct, got %s", fqn, rt.Kind())
	}
	if rt.Kind() == reflect.Pointer && rv.IsNil() {
		return fmt.Errorf("rpcserver: service %q pointer must not be nil", fqn)
	}

	discovered := make(map[string]registeredMethod)
	for i := 0; i < rt.NumMethod(); i++ {
		m := rt.Method(i)
		if !m.IsExported() {
			continue
		}
		if _, blocked := blockedServiceMethods[m.Name]; blocked {
			continue
		}

		mt := m.Type
		// First param is receiver.
		inTypes := make([]reflect.Type, 0, mt.NumIn()-1)
		skip := false
		for p := 1; p < mt.NumIn(); p++ {
			pt := mt.In(p)
			if !isJSONParamType(pt) {
				skip = true
				break
			}
			inTypes = append(inTypes, pt)
		}
		if skip {
			continue
		}

		outKind, ok := classifyReturnKind(mt)
		if !ok {
			continue
		}

		fullName := fqn + "." + m.Name
		discovered[fullName] = registeredMethod{
			receiver: rv,
			fn:       m.Func,
			inTypes:  inTypes,
			outKind:  outKind,
		}
	}

	if len(discovered) == 0 {
		return fmt.Errorf("rpcserver: service %q has no registerable exported methods", fqn)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for name := range discovered {
		if _, exists := s.methods[name]; exists {
			return fmt.Errorf("rpcserver: method %q already registered", name)
		}
	}
	for name, rm := range discovered {
		s.methods[name] = rm
	}
	return nil
}

func isJSONParamType(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return false
	case reflect.Interface:
		return t.NumMethod() == 0
	default:
		return true
	}
}

func classifyReturnKind(mt reflect.Type) (returnKind, bool) {
	switch mt.NumOut() {
	case 0:
		return returnVoid, true
	case 1:
		if mt.Out(0).Implements(errorType) {
			return returnError, true
		}
		return returnValue, true
	case 2:
		if !mt.Out(1).Implements(errorType) {
			return returnVoid, false
		}
		return returnValueError, true
	default:
		return returnVoid, false
	}
}

// Emit broadcasts an event envelope {"event": event, "data": data} to all
// connected WebSocket shell clients without blocking. Slow clients drop their
// oldest queued event rather than stalling the caller.
func (s *Server) Emit(event string, data any) {
	payload, err := json.Marshal(eventEnvelope{
		Event: event,
		Data:  data,
	})
	if err != nil {
		return
	}

	s.clientsMu.RLock()
	defer s.clientsMu.RUnlock()
	if s.closed || len(s.clients) == 0 {
		return
	}

	for c := range s.clients {
		select {
		case c.ch <- payload:
		default:
			// Drop oldest queued message and enqueue the newest one best-effort.
			select {
			case <-c.ch:
			default:
			}
			select {
			case c.ch <- payload:
			default:
			}
		}
	}
}

// Close gracefully shuts down the HTTP server and closes all active WebSocket
// client connections. Calling Close multiple times is safe.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.clientsMu.Lock()
		s.closed = true
		clients := make([]*wsClient, 0, len(s.clients))
		for c := range s.clients {
			clients = append(clients, c)
		}
		s.clientsMu.Unlock()

		for _, c := range clients {
			c.signalClose()
			if c.conn != nil {
				_ = c.conn.CloseNow()
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		err := s.httpServer.Shutdown(ctx)
		if err != nil {
			_ = s.httpServer.Close()
		}
		s.wg.Wait()
		if !errors.Is(err, http.ErrServerClosed) {
			s.closeErr = err
		}
	})
	return s.closeErr
}

func (s *Server) tokenMatches(candidate string) bool {
	if len(candidate) != len(s.tokenBytes) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), s.tokenBytes) == 1
}

func (s *Server) originAllowed(origin string) bool {
	return origin == s.origin
}

func (s *Server) hostAllowed(r *http.Request) bool {
	return r.Host == s.host
}

func (s *Server) isDisallowedFetchMetadata(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return true
	}
	dest := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Dest")))
	return dest == "iframe" || dest == "frame" || dest == "embed" || dest == "object"
}

func (s *Server) scrubToken(msg string) string {
	if msg == "" || s.token == "" {
		return msg
	}
	return strings.ReplaceAll(msg, s.token, "[REDACTED]")
}

func setBaseSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, payload rpcResponse) {
	setBaseSecurityHeaders(w)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) handleRPC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeJSON(w, http.StatusMethodNotAllowed, rpcResponse{Error: "method not allowed"})
		return
	}
	if !s.hostAllowed(r) || s.isDisallowedFetchMetadata(r) {
		s.writeJSON(w, http.StatusForbidden, rpcResponse{Error: "forbidden"})
		return
	}
	if !s.originAllowed(r.Header.Get("Origin")) {
		s.writeJSON(w, http.StatusForbidden, rpcResponse{Error: "forbidden"})
		return
	}
	if !s.tokenMatches(r.Header.Get("X-Apex-Token")) {
		s.writeJSON(w, http.StatusForbidden, rpcResponse{Error: "forbidden"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRPCBodyBytes)
	defer func() {
		_ = r.Body.Close()
	}()

	var req rpcRequest
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			s.writeJSON(w, http.StatusRequestEntityTooLarge, rpcResponse{Error: "request body too large"})
			return
		}
		s.writeJSON(w, http.StatusBadRequest, rpcResponse{Error: "invalid JSON body"})
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			s.writeJSON(w, http.StatusRequestEntityTooLarge, rpcResponse{Error: "request body too large"})
			return
		}
		s.writeJSON(w, http.StatusBadRequest, rpcResponse{Error: "invalid JSON body"})
		return
	}

	req.Method = strings.TrimSpace(req.Method)
	if req.Method == "" {
		s.writeJSON(w, http.StatusBadRequest, rpcResponse{Error: "missing method"})
		return
	}

	s.mu.RLock()
	rm, ok := s.methods[req.Method]
	s.mu.RUnlock()
	if !ok {
		s.writeJSON(w, http.StatusNotFound, rpcResponse{Error: "unknown method: " + s.scrubToken(req.Method)})
		return
	}

	if len(req.Args) > len(rm.inTypes) {
		s.writeJSON(w, http.StatusBadRequest, rpcResponse{
			Error: fmt.Sprintf("too many arguments: got %d, want at most %d", len(req.Args), len(rm.inTypes)),
		})
		return
	}

	callArgs := make([]reflect.Value, len(rm.inTypes)+1)
	callArgs[0] = rm.receiver
	for i, pt := range rm.inTypes {
		if i >= len(req.Args) || len(bytes.TrimSpace(req.Args[i])) == 0 {
			callArgs[i+1] = reflect.Zero(pt)
			continue
		}
		ptr := reflect.New(pt)
		if err := json.Unmarshal(req.Args[i], ptr.Interface()); err != nil {
			s.writeJSON(w, http.StatusBadRequest, rpcResponse{
				Error: s.scrubToken(fmt.Sprintf("invalid argument %d: %v", i, err)),
			})
			return
		}
		callArgs[i+1] = ptr.Elem()
	}

	var (
		res       any
		callErr   error
		panicked  bool
	)
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		outs := rm.fn.Call(callArgs)
		switch rm.outKind {
		case returnVoid:
			// Nothing to return.
		case returnValue:
			res = outs[0].Interface()
		case returnError:
			if !outs[0].IsNil() {
				callErr = outs[0].Interface().(error)
			}
		case returnValueError:
			if !outs[1].IsNil() {
				callErr = outs[1].Interface().(error)
			} else {
				res = outs[0].Interface()
			}
		}
	}()

	if panicked {
		s.writeJSON(w, http.StatusInternalServerError, rpcResponse{Error: "internal server error"})
		return
	}
	if callErr != nil {
		s.writeJSON(w, http.StatusOK, rpcResponse{Error: s.scrubToken(callErr.Error())})
		return
	}
	s.writeJSON(w, http.StatusOK, rpcResponse{Result: res})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.writeJSON(w, http.StatusMethodNotAllowed, rpcResponse{Error: "method not allowed"})
		return
	}
	if !s.hostAllowed(r) || s.isDisallowedFetchMetadata(r) {
		s.writeJSON(w, http.StatusForbidden, rpcResponse{Error: "forbidden"})
		return
	}
	if !s.originAllowed(r.Header.Get("Origin")) {
		s.writeJSON(w, http.StatusForbidden, rpcResponse{Error: "forbidden"})
		return
	}
	tok := r.URL.Query().Get("token")
	if tok == "" {
		tok = r.Header.Get("X-Apex-Token")
	}
	if !s.tokenMatches(tok) {
		s.writeJSON(w, http.StatusForbidden, rpcResponse{Error: "forbidden"})
		return
	}

	s.clientsMu.RLock()
	alreadyClosed := s.closed
	s.clientsMu.RUnlock()
	if alreadyClosed {
		s.writeJSON(w, http.StatusServiceUnavailable, rpcResponse{Error: "server shutting down"})
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: false,
	})
	if err != nil {
		return
	}
	conn.SetReadLimit(maxWSMsgBytes)

	client := &wsClient{
		conn: conn,
		ch:   make(chan []byte, eventBufferSize),
		done: make(chan struct{}),
	}

	s.clientsMu.Lock()
	if s.closed {
		s.clientsMu.Unlock()
		_ = conn.Close(websocket.StatusGoingAway, "server shutting down")
		return
	}
	s.clients[client] = struct{}{}
	s.clientsMu.Unlock()

	s.wg.Add(1)
	defer func() {
		s.clientsMu.Lock()
		delete(s.clients, client)
		s.clientsMu.Unlock()
		client.signalClose()
		_ = conn.CloseNow()
		s.wg.Done()
	}()

	ctx := conn.CloseRead(r.Context())
	for {
		select {
		case <-ctx.Done():
			return
		case <-client.done:
			return
		case msg := <-client.ch:
			writeCtx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
			err := conn.Write(writeCtx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		setBaseSecurityHeaders(w)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.hostAllowed(r) || s.isDisallowedFetchMetadata(r) {
		setBaseSecurityHeaders(w)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if orig := r.Header.Get("Origin"); orig != "" && !s.originAllowed(orig) {
		setBaseSecurityHeaders(w)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	rawPath := r.URL.Path
	if strings.Contains(rawPath, "\\") || strings.ContainsRune(rawPath, 0) {
		setBaseSecurityHeaders(w)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	clean := strings.TrimPrefix(path.Clean("/"+rawPath), "/")
	if clean == "" || clean == "." || clean == "index.html" {
		s.serveIndexHTML(w, r)
		return
	}
	if strings.HasPrefix(clean, "..") {
		setBaseSecurityHeaders(w)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	info, err := fs.Stat(s.assets, clean)
	if err != nil {
		if path.Ext(clean) == "" {
			s.serveIndexHTML(w, r)
			return
		}
		setBaseSecurityHeaders(w)
		http.NotFound(w, r)
		return
	}
	if info.IsDir() {
		s.serveIndexHTML(w, r)
		return
	}

	data, err := fs.ReadFile(s.assets, clean)
	if err != nil {
		setBaseSecurityHeaders(w)
		http.NotFound(w, r)
		return
	}

	setBaseSecurityHeaders(w)
	if ct := mime.TypeByExtension(path.Ext(clean)); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", http.DetectContentType(data))
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), bytes.NewReader(data))
}

func (s *Server) serveIndexHTML(w http.ResponseWriter, r *http.Request) {
	raw, err := fs.ReadFile(s.assets, "index.html")
	if err != nil {
		setBaseSecurityHeaders(w)
		http.Error(w, "index.html not found", http.StatusInternalServerError)
		return
	}

	cfg := struct {
		RPCURL string `json:"rpcUrl"`
		WSURL  string `json:"wsUrl"`
		Token  string `json:"token"`
	}{
		RPCURL: "/rpc",
		WSURL:  s.wsURL,
		Token:  s.token,
	}
	cfgJSON, err := json.Marshal(cfg)
	if err != nil {
		setBaseSecurityHeaders(w)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	scriptTag := fmt.Sprintf(`<script>window.__APEX_RPC__=Object.freeze(%s);</script>`, cfgJSON)
	injected := injectHeadScript(raw, scriptTag)

	setBaseSecurityHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(injected)
}

func injectHeadScript(html []byte, scriptTag string) []byte {
	lower := bytes.ToLower(html)
	if idx := bytes.Index(lower, []byte("</head>")); idx >= 0 {
		out := make([]byte, 0, len(html)+len(scriptTag))
		out = append(out, html[:idx]...)
		out = append(out, scriptTag...)
		out = append(out, html[idx:]...)
		return out
	}
	if idx := bytes.Index(lower, []byte("<head")); idx >= 0 {
		if closeIdx := bytes.IndexByte(html[idx:], '>'); closeIdx >= 0 {
			insertAt := idx + closeIdx + 1
			out := make([]byte, 0, len(html)+len(scriptTag))
			out = append(out, html[:insertAt]...)
			out = append(out, scriptTag...)
			out = append(out, html[insertAt:]...)
			return out
		}
	}
	out := make([]byte, 0, len(html)+len(scriptTag))
	out = append(out, scriptTag...)
	out = append(out, html...)
	return out
}
