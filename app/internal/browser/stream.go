package browser

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	streamFrameKindPNG = byte(1)
	streamHeaderLen    = 13 // [1B kind][4B seq][2B x][2B y][2B w][2B h]
)

type streamServer struct {
	mgr      *Manager
	ln       net.Listener
	srv      *http.Server
	token    string
	urlBase  string
	mu       sync.Mutex
	closed   bool
}

func newStreamServer(mgr *Manager) (*streamServer, error) {
	var tb [32]byte // 256-bit token
	if _, err := rand.Read(tb[:]); err != nil {
		return nil, fmt.Errorf("browser: generate stream token: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("browser: bind loopback stream listener: %w", err)
	}

	s := &streamServer{
		mgr:     mgr,
		ln:      ln,
		token:   hex.EncodeToString(tb[:]),
		urlBase: fmt.Sprintf("ws://%s/ws/browser", ln.Addr().String()),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ws/browser", s.handleWS)

	s.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = s.srv.Serve(ln)
	}()
	return s, nil
}

func (s *streamServer) endpointForTab(tabID string) StreamEndpointInfo {
	return StreamEndpointInfo{
		URL:   s.urlBase,
		Token: s.token,
		TabID: tabID,
	}
}

func (s *streamServer) validToken(candidate string) bool {
	if candidate == "" || s.token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(s.token)) == 1
}

func (s *streamServer) handleWS(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if token == "" {
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		}
	}
	if !s.validToken(token) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	tabID := strings.TrimSpace(r.URL.Query().Get("tab"))
	if tabID == "" {
		http.Error(w, "missing tab parameter", http.StatusBadRequest)
		return
	}
	if _, err := s.mgr.GetTab(tabID); err != nil {
		http.Error(w, "tab not found", http.StatusNotFound)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Loopback token-authenticated Wails WebView origin
	})
	if err != nil {
		return
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "bye") }()
	conn.SetReadLimit(1 << 20)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Upstream reader: forward Human Mode input packets to DispatchHumanInput.
	go func() {
		defer cancel()
		for {
			msgType, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if msgType != websocket.MessageText {
				continue
			}
			var ev TrustedInputEvent
			if err := json.Unmarshal(data, &ev); err != nil {
				continue
			}
			if ev.Kind == "" || ev.Kind == "ping" {
				continue
			}
			_ = s.mgr.DispatchHumanInput(ctx, tabID, ev)
		}
	}()

	// Downstream writer: push PNG frames + JSON ref metadata.
	var seq uint32
	ticker := time.NewTicker(125 * time.Millisecond) // ~8 fps smooth default without saturating CPU
	defer ticker.Stop()

	sendFrame := func() error {
		shot, err := s.mgr.Screenshot(ctx, ScreenshotOptions{
			TabID:       tabID,
			MaskSecrets: true,
			ForAgent:    false,
		})
		if err != nil {
			return err
		}
		seq++
		pkt := make([]byte, streamHeaderLen+len(shot.PNG))
		pkt[0] = streamFrameKindPNG
		binary.BigEndian.PutUint32(pkt[1:5], seq)
		binary.BigEndian.PutUint16(pkt[5:7], 0)
		binary.BigEndian.PutUint16(pkt[7:9], 0)
		binary.BigEndian.PutUint16(pkt[9:11], uint16(shot.Width))
		binary.BigEndian.PutUint16(pkt[11:13], uint16(shot.Height))
		copy(pkt[streamHeaderLen:], shot.PNG)

		wctx, wcancel := context.WithTimeout(ctx, 2*time.Second)
		err = conn.Write(wctx, websocket.MessageBinary, pkt)
		wcancel()
		if err != nil {
			return err
		}

		if mt, ok := s.mgr.lookupTab(tabID); ok {
			mt.mu.RLock()
			meta := map[string]any{
				"type":        "refs",
				"tabId":       tabID,
				"width":       shot.Width,
				"height":      shot.Height,
				"state":       mt.info.State,
				"inputMode":   mt.info.InputMode,
				"humanReason": mt.info.HumanReason,
				"refs":        mt.refList,
			}
			mt.mu.RUnlock()
			if raw, err := json.Marshal(meta); err == nil {
				mctx, mcancel := context.WithTimeout(ctx, time.Second)
				_ = conn.Write(mctx, websocket.MessageText, raw)
				mcancel()
			}
		}
		return nil
	}

	// Send initial frame immediately.
	_ = sendFrame()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := sendFrame(); err != nil {
				// Tab may have closed.
				if _, ok := s.mgr.lookupTab(tabID); !ok {
					return
				}
			}
		}
	}
}

func (s *streamServer) close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return s.srv.Shutdown(ctx)
}
