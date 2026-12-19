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
	streamFrameKindPNG  = byte(1)
	streamFrameKindJPEG = byte(2)
	streamHeaderLen     = 13 // [1B kind][4B seq][2B x][2B y][2B w][2B h]
	streamJPEGQuality   = 75

	streamIntervalActive = 16 * time.Millisecond  // ~60 fps right after input/change
	streamIntervalWarm   = 33 * time.Millisecond  // ~30 fps after 8 unchanged frames
	streamIntervalCool   = 80 * time.Millisecond  // ~12.5 fps after 20 unchanged frames
	streamIntervalIdle   = 250 * time.Millisecond // 4 fps after 40 unchanged frames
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

	// Coalesced non-blocking input pipeline: conn.Read never blocks on DispatchHumanInput.
	moveCh := make(chan TrustedInputEvent, 1)
	inputCh := make(chan TrustedInputEvent, 64)
	nudgeCh := make(chan struct{}, 1)
	nudge := func() {
		select {
		case nudgeCh <- struct{}{}:
		default:
		}
	}

	// Dedicated input worker: prioritizes discrete events (clicks/keys/wheel) over coalesced moves.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-inputCh:
				_ = s.mgr.DispatchHumanInput(ctx, tabID, ev)
				nudge()
				continue
			default:
			}
			select {
			case <-ctx.Done():
				return
			case ev := <-inputCh:
				_ = s.mgr.DispatchHumanInput(ctx, tabID, ev)
				nudge()
			case ev := <-moveCh:
				_ = s.mgr.DispatchHumanInput(ctx, tabID, ev)
				nudge()
			}
		}
	}()

	// Upstream reader: enqueue Human Mode input packets without blocking.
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
			if ev.Kind == "move" {
				select {
				case <-moveCh:
				default:
				}
				select {
				case moveCh <- ev:
				default:
				}
				continue
			}
			select {
			case inputCh <- ev:
			default:
			}
		}
	}()

	type metaFingerprint struct {
		width       int
		height      int
		state       TabState
		inputMode   InputMode
		humanReason string
		epoch       uint64
	}

	// Downstream writer: adaptive ~60 fps JPEG/PNG frame stream + change-gated JSON ref metadata.
	var lastSeq uint64
	var wsSeq uint32
	var unchangedStreak int
	var lastMeta metaFingerprint
	var haveMeta bool

	nextInterval := func(streak int) time.Duration {
		switch {
		case streak >= 40:
			return streamIntervalIdle
		case streak >= 20:
			return streamIntervalCool
		case streak >= 8:
			return streamIntervalWarm
		default:
			return streamIntervalActive
		}
	}

	sendFrame := func() (changed bool, err error) {
		frame, err := s.mgr.ReadLiveFrame(ctx, tabID, lastSeq, streamJPEGQuality)
		if err != nil {
			return false, err
		}
		lastSeq = frame.Seq
		if !frame.Unchanged && len(frame.Data) > 0 {
			wsSeq++
			pkt := make([]byte, streamHeaderLen+len(frame.Data))
			if frame.Format == "jpeg" {
				pkt[0] = streamFrameKindJPEG
			} else {
				pkt[0] = streamFrameKindPNG
			}
			binary.BigEndian.PutUint32(pkt[1:5], wsSeq)
			binary.BigEndian.PutUint16(pkt[5:7], 0)
			binary.BigEndian.PutUint16(pkt[7:9], 0)
			binary.BigEndian.PutUint16(pkt[9:11], uint16(frame.Width))
			binary.BigEndian.PutUint16(pkt[11:13], uint16(frame.Height))
			copy(pkt[streamHeaderLen:], frame.Data)

			wctx, wcancel := context.WithTimeout(ctx, 2*time.Second)
			err = conn.Write(wctx, websocket.MessageBinary, pkt)
			wcancel()
			if err != nil {
				return false, err
			}
			changed = true
		}

		if mt, ok := s.mgr.lookupTab(tabID); ok {
			mt.mu.RLock()
			fp := metaFingerprint{
				width:       frame.Width,
				height:      frame.Height,
				state:       mt.info.State,
				inputMode:   mt.info.InputMode,
				humanReason: mt.info.HumanReason,
				epoch:       mt.info.SnapshotEpoch,
			}
			var raw []byte
			var marshalErr error
			if !haveMeta || fp != lastMeta {
				meta := map[string]any{
					"type":        "refs",
					"tabId":       tabID,
					"width":       frame.Width,
					"height":      frame.Height,
					"state":       mt.info.State,
					"inputMode":   mt.info.InputMode,
					"humanReason": mt.info.HumanReason,
					"refs":        mt.refList,
				}
				raw, marshalErr = json.Marshal(meta)
			}
			mt.mu.RUnlock()
			if raw != nil && marshalErr == nil {
				mctx, mcancel := context.WithTimeout(ctx, time.Second)
				writeErr := conn.Write(mctx, websocket.MessageText, raw)
				mcancel()
				if writeErr == nil {
					lastMeta = fp
					haveMeta = true
				}
			}
		}
		return changed, nil
	}

	// Send initial frame immediately.
	if changed, err := sendFrame(); err != nil {
		if _, ok := s.mgr.lookupTab(tabID); !ok {
			return
		}
		unchangedStreak = 1
	} else if !changed {
		unchangedStreak = 1
	}

	timer := time.NewTimer(nextInterval(unchangedStreak))
	defer timer.Stop()
	resetTimer := func(d time.Duration) {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(d)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-nudgeCh:
			unchangedStreak = 0
			if _, err := sendFrame(); err != nil {
				if _, ok := s.mgr.lookupTab(tabID); !ok {
					return
				}
			}
			resetTimer(streamIntervalActive)
		case <-timer.C:
			changed, err := sendFrame()
			if err != nil {
				// Tab may have closed.
				if _, ok := s.mgr.lookupTab(tabID); !ok {
					return
				}
				unchangedStreak++
			} else if changed {
				unchangedStreak = 0
			} else {
				unchangedStreak++
			}
			timer.Reset(nextInterval(unchangedStreak))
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
