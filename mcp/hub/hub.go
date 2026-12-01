package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"apex/mcp/protocol"
)

// PeerMode distinguishes interactive live sessions from SDK-hosted peers.
const (
	ModeLive = "live"
	ModeSDK  = "sdk"
)

// Peer describes a Collaboration Agent known to the MCP hub.
type Peer struct {
	ID                 string    `json:"id"` // canonical: <repoName>:<agent> or <agent>
	Name               string    `json:"name"`
	Repo               string    `json:"repo,omitempty"`
	Harness            string    `json:"harness"`
	Role               string    `json:"role,omitempty"`
	Mode               string    `json:"mode"` // "live" | "sdk"
	Model              string    `json:"model,omitempty"`
	SystemInstructions string    `json:"system_instructions,omitempty"`
	Status             string    `json:"status"` // "online" | "idle" | "busy"
	RegisteredAt       time.Time `json:"registered_at"`
	LastSeenAt         time.Time `json:"last_seen_at"`
}

// Message is one peer-to-peer message stored in the hub's thread log.
type Message struct {
	ID        string    `json:"id"`
	ThreadID  string    `json:"thread_id"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Body      string    `json:"body"`
	Timestamp time.Time `json:"timestamp"`
	Read      bool      `json:"read"`
}

// Config optionally pre-registers SDK-backed Collaboration Agents at daemon startup.
type Config struct {
	Peers []PeerConfig `json:"peers"`
}

// PeerConfig defines a pre-configured SDK-backed peer agent.
type PeerConfig struct {
	Name               string `json:"name"`
	Repo               string `json:"repo"`
	Harness            string `json:"harness"` // agy | claude | codex
	Role               string `json:"role,omitempty"`
	Model              string `json:"model,omitempty"`
	SystemInstructions string `json:"system_instructions,omitempty"`
}

// Hub coordinates peer discovery, message threads, and SDK-backed agent sessions.
type Hub struct {
	stateDir string
	driver   Driver

	mu       sync.Mutex
	peers    map[string]*Peer
	messages []*Message
	sessions map[string]Session
	msgSeq   int
}

// New creates a Hub persisted under stateDir (empty string disables persistence).
func New(stateDir string, driver Driver) (*Hub, error) {
	h := &Hub{
		stateDir: stateDir,
		driver:   driver,
		peers:    make(map[string]*Peer),
		sessions: make(map[string]Session),
	}
	if stateDir != "" {
		if err := os.MkdirAll(stateDir, 0o755); err != nil {
			return nil, fmt.Errorf("create state dir %s: %w", stateDir, err)
		}
		if err := h.loadState(); err != nil {
			return nil, err
		}
	}
	return h, nil
}

// LoadConfig registers pre-configured SDK peers from cfg.
func (h *Hub) LoadConfig(cfg Config) error {
	for _, pc := range cfg.Peers {
		_, err := h.Register(Peer{
			Name:               pc.Name,
			Repo:               pc.Repo,
			Harness:            pc.Harness,
			Role:               pc.Role,
			Mode:               ModeSDK,
			Model:              pc.Model,
			SystemInstructions: pc.SystemInstructions,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Close shuts down all active SDK driver sessions.
func (h *Hub) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	var errs []error
	for id, sess := range h.sessions {
		if err := sess.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close session %s: %w", id, err))
		}
		delete(h.sessions, id)
	}
	return errors.Join(errs...)
}

func canonicalPeerID(name, repo string) string {
	name = strings.TrimSpace(name)
	if repo == "" {
		return name
	}
	base := filepath.Base(filepath.Clean(repo))
	if base == "" || base == "." || base == string(filepath.Separator) {
		return name
	}
	return base + ":" + name
}

// Register adds or updates a peer Collaboration Agent in the registry.
func (h *Hub) Register(p Peer) (*Peer, error) {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return nil, errors.New("name is required")
	}
	if p.Mode == "" {
		p.Mode = ModeLive
	}
	if p.Mode != ModeLive && p.Mode != ModeSDK {
		return nil, fmt.Errorf("mode must be %q or %q", ModeLive, ModeSDK)
	}
	p.Harness = strings.ToLower(strings.TrimSpace(p.Harness))
	if p.Harness == "" {
		return nil, errors.New("harness is required")
	}
	if p.Mode == ModeSDK && !ValidHarness(p.Harness) {
		return nil, fmt.Errorf("sdk mode requires harness agy, claude, or codex (got %q)", p.Harness)
	}
	if p.Repo != "" {
		if abs, err := filepath.Abs(p.Repo); err == nil {
			p.Repo = abs
		}
	}
	p.ID = canonicalPeerID(p.Name, p.Repo)
	now := time.Now().UTC()
	p.RegisteredAt = now
	p.LastSeenAt = now
	if p.Mode == ModeSDK {
		p.Status = "idle"
	} else {
		p.Status = "online"
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	cp := p
	h.peers[cp.ID] = &cp
	if err := h.savePeersLocked(); err != nil {
		return nil, err
	}
	out := cp
	return &out, nil
}

// Unregister removes a peer and closes any active SDK session for it.
func (h *Hub) Unregister(target string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	p, err := h.resolveLocked(target)
	if err != nil {
		return err
	}
	if sess, ok := h.sessions[p.ID]; ok {
		_ = sess.Close()
		delete(h.sessions, p.ID)
	}
	delete(h.peers, p.ID)
	return h.savePeersLocked()
}

// PeerSummary is returned by List.
type PeerSummary struct {
	Peer
	UnreadCount   int  `json:"unread_count"`
	SessionActive bool `json:"session_active"`
}

// List returns all registered peers sorted by ID.
func (h *Hub) List() []PeerSummary {
	h.mu.Lock()
	defer h.mu.Unlock()
	unread := make(map[string]int)
	for _, m := range h.messages {
		if !m.Read {
			unread[m.To]++
		}
	}
	out := make([]PeerSummary, 0, len(h.peers))
	for _, p := range h.peers {
		_, active := h.sessions[p.ID]
		out = append(out, PeerSummary{
			Peer:          *p,
			UnreadCount:   unread[p.ID],
			SessionActive: active,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// SendResult describes the outcome of Send.
type SendResult struct {
	MessageID string `json:"message_id"`
	ThreadID  string `json:"thread_id"`
	To        string `json:"to"`
	Mode      string `json:"mode"`
	Reply     string `json:"reply,omitempty"`
	ReplyID   string `json:"reply_id,omitempty"`
}

// Send delivers a message to a peer. For live peers it appends to the mailbox;
// for SDK-backed peers it invokes the peer's long-running official SDK session
// and records both the request and reply.
func (h *Hub) Send(ctx context.Context, from, to, body, threadID string) (*SendResult, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, errors.New("message is required")
	}
	if from == "" {
		from = "unknown"
	}

	h.mu.Lock()
	peer, err := h.resolveLocked(to)
	if err != nil {
		h.mu.Unlock()
		return nil, err
	}
	if threadID == "" {
		threadID = defaultThreadID(from, peer.ID)
	}
	reqMsg := h.appendMessageLocked(threadID, from, peer.ID, body, peer.Mode == ModeSDK)
	mode := peer.Mode
	peerCopy := *peer
	if mode == ModeSDK {
		peer.Status = "busy"
	}
	h.mu.Unlock()

	res := &SendResult{
		MessageID: reqMsg.ID,
		ThreadID:  threadID,
		To:        peerCopy.ID,
		Mode:      mode,
	}
	if mode == ModeLive {
		return res, nil
	}

	// SDK-backed peer: obtain or start persistent official SDK session.
	sess, err := h.getOrStartSession(ctx, peerCopy)
	if err != nil {
		h.setStatus(peerCopy.ID, "idle")
		return nil, err
	}

	framedPrompt := fmt.Sprintf("[Peer message from %s | thread %s]\n%s", from, threadID, body)
	reply, err := sess.Send(ctx, framedPrompt)
	h.setStatus(peerCopy.ID, "idle")
	if err != nil {
		return nil, fmt.Errorf("sdk peer %s (%s): %w", peerCopy.ID, peerCopy.Harness, err)
	}

	h.mu.Lock()
	replyMsg := h.appendMessageLocked(threadID, peerCopy.ID, from, reply, true)
	if p, ok := h.peers[peerCopy.ID]; ok {
		p.LastSeenAt = time.Now().UTC()
	}
	h.mu.Unlock()

	res.Reply = reply
	res.ReplyID = replyMsg.ID
	return res, nil
}

// Read returns messages addressed to agent (or matching threadID).
func (h *Hub) Read(agent, threadID string, unreadOnly, markRead bool, limit int) ([]Message, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	var targetID string
	if agent != "" {
		if p, err := h.resolveLocked(agent); err == nil {
			targetID = p.ID
			p.LastSeenAt = time.Now().UTC()
		} else {
			targetID = agent
		}
	}

	var out []Message
	changed := false
	for _, m := range h.messages {
		if targetID != "" && m.To != targetID && m.From != targetID {
			continue
		}
		if threadID != "" && m.ThreadID != threadID {
			continue
		}
		if unreadOnly && m.Read {
			continue
		}
		out = append(out, *m)
		if markRead && !m.Read && (targetID == "" || m.To == targetID) {
			m.Read = true
			changed = true
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	if changed {
		_ = h.rewriteMessagesLocked()
	}
	return out, nil
}

func (h *Hub) getOrStartSession(ctx context.Context, p Peer) (Session, error) {
	h.mu.Lock()
	if sess, ok := h.sessions[p.ID]; ok {
		h.mu.Unlock()
		return sess, nil
	}
	driver := h.driver
	h.mu.Unlock()

	if driver == nil {
		return nil, errors.New("no SDK driver configured on this hub")
	}
	spec := SessionSpec{
		Agent:              p.Name,
		Repo:               p.Repo,
		Harness:            p.Harness,
		Model:              p.Model,
		SystemInstructions: buildSystemInstructions(p.Repo, p.Name, p.SystemInstructions),
	}
	sess, err := driver.Start(ctx, spec)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if existing, ok := h.sessions[p.ID]; ok {
		_ = sess.Close()
		return existing, nil
	}
	h.sessions[p.ID] = sess
	return sess, nil
}

func (h *Hub) setStatus(id, status string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p, ok := h.peers[id]; ok {
		p.Status = status
		p.LastSeenAt = time.Now().UTC()
	}
}

func (h *Hub) resolveLocked(target string) (*Peer, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, errors.New("peer target is required")
	}
	if p, ok := h.peers[target]; ok {
		return p, nil
	}
	var matches []*Peer
	for _, p := range h.peers {
		if p.Name == target {
			matches = append(matches, p)
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("peer %q not found; call peer_list to see registered peers", target)
	case 1:
		return matches[0], nil
	default:
		ids := make([]string, len(matches))
		for i, m := range matches {
			ids[i] = m.ID
		}
		sort.Strings(ids)
		return nil, fmt.Errorf("peer %q is ambiguous (%s); use full <repo>:<agent> id", target, strings.Join(ids, ", "))
	}
}

func defaultThreadID(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + "<->" + b
}

func (h *Hub) appendMessageLocked(threadID, from, to, body string, read bool) *Message {
	h.msgSeq++
	m := &Message{
		ID:        fmt.Sprintf("m%05d", h.msgSeq),
		ThreadID:  threadID,
		From:      from,
		To:        to,
		Body:      body,
		Timestamp: time.Now().UTC(),
		Read:      read,
	}
	h.messages = append(h.messages, m)
	_ = h.appendMessageFileLocked(m)
	return m
}

func (h *Hub) loadState() error {
	peersPath := filepath.Join(h.stateDir, "peers.json")
	if b, err := os.ReadFile(peersPath); err == nil && len(b) > 0 {
		var list []*Peer
		if err := json.Unmarshal(b, &list); err != nil {
			return fmt.Errorf("load %s: %w", peersPath, err)
		}
		for _, p := range list {
			if p.ID != "" {
				h.peers[p.ID] = p
			}
		}
	}
	msgPath := filepath.Join(h.stateDir, "messages.jsonl")
	f, err := os.Open(msgPath)
	if err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var m Message
			if err := json.Unmarshal([]byte(line), &m); err == nil {
				h.messages = append(h.messages, &m)
				h.msgSeq++
			}
		}
	}
	return nil
}

func (h *Hub) savePeersLocked() error {
	if h.stateDir == "" {
		return nil
	}
	list := make([]*Peer, 0, len(h.peers))
	for _, p := range h.peers {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(h.stateDir, "peers.json.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(h.stateDir, "peers.json"))
}

func (h *Hub) appendMessageFileLocked(m *Message) error {
	if h.stateDir == "" {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(h.stateDir, "messages.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "%s\n", b)
	return err
}

func (h *Hub) rewriteMessagesLocked() error {
	if h.stateDir == "" {
		return nil
	}
	tmp := filepath.Join(h.stateDir, "messages.jsonl.tmp")
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	for _, m := range h.messages {
		b, err := json.Marshal(m)
		if err != nil {
			_ = f.Close()
			return err
		}
		if _, err := fmt.Fprintf(f, "%s\n", b); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(h.stateDir, "messages.jsonl"))
}

// RegisterTools binds the five peer collaboration MCP tools onto srv.
func (h *Hub) RegisterTools(srv *protocol.Server) {
	srv.RegisterTool(protocol.Tool{
		Name:        "peer_register",
		Description: "Register a Collaboration Agent with the Apex peer hub (live interactive session or SDK-backed peer).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":                map[string]any{"type": "string", "description": "Agent name (matches its skill directory, e.g. dev, ops)."},
				"repo":                map[string]any{"type": "string", "description": "Absolute path to the agent's home repository."},
				"harness":             map[string]any{"type": "string", "description": "Harness name: agy, claude, codex, or another harness."},
				"role":                map[string]any{"type": "string", "description": "Optional one-line role description."},
				"mode":                map[string]any{"type": "string", "enum": []string{"live", "sdk"}, "description": "live (default) for an interactive session; sdk for a daemon-hosted official Agent SDK session."},
				"model":               map[string]any{"type": "string", "description": "Optional model id for sdk mode."},
				"system_instructions": map[string]any{"type": "string", "description": "Optional extra system instructions for sdk mode."},
			},
			"required": []string{"name", "harness"},
		},
	}, func(_ context.Context, raw json.RawMessage) (string, error) {
		var p Peer
		if err := json.Unmarshal(raw, &p); err != nil {
			return "", err
		}
		reg, err := h.Register(p)
		if err != nil {
			return "", err
		}
		return mustJSON(reg), nil
	})

	srv.RegisterTool(protocol.Tool{
		Name:        "peer_list",
		Description: "List all registered peer Collaboration Agents (live and SDK-backed), their harness, repo, status, and unread count.",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
	}, func(_ context.Context, _ json.RawMessage) (string, error) {
		return mustJSON(map[string]any{"peers": h.List()}), nil
	})

	srv.RegisterTool(protocol.Tool{
		Name:        "peer_send",
		Description: "Send a message to a peer Collaboration Agent. Live peers receive it in their mailbox; SDK-backed peers (agy, claude, codex) run via their official Agent SDK and return the reply.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"to":        map[string]any{"type": "string", "description": "Peer name or full <repo>:<agent> id from peer_list."},
				"message":   map[string]any{"type": "string", "description": "Message body to send to the peer."},
				"from":      map[string]any{"type": "string", "description": "Sender agent id (e.g. <repo>:<agent>)."},
				"thread_id": map[string]any{"type": "string", "description": "Optional thread id to continue an existing conversation."},
			},
			"required": []string{"to", "message"},
		},
	}, func(ctx context.Context, raw json.RawMessage) (string, error) {
		var args struct {
			To       string `json:"to"`
			Message  string `json:"message"`
			From     string `json:"from"`
			ThreadID string `json:"thread_id"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return "", err
		}
		res, err := h.Send(ctx, args.From, args.To, args.Message, args.ThreadID)
		if err != nil {
			return "", err
		}
		return mustJSON(res), nil
	})

	srv.RegisterTool(protocol.Tool{
		Name:        "peer_read",
		Description: "Read peer messages for an agent or thread.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"agent":       map[string]any{"type": "string", "description": "Agent name or <repo>:<agent> id."},
				"thread_id":   map[string]any{"type": "string", "description": "Optional thread id filter."},
				"unread_only": map[string]any{"type": "boolean", "description": "Return only unread messages."},
				"mark_read":   map[string]any{"type": "boolean", "description": "Mark returned messages addressed to agent as read (default true)."},
				"limit":       map[string]any{"type": "integer", "description": "Maximum number of recent messages to return."},
			},
		},
	}, func(_ context.Context, raw json.RawMessage) (string, error) {
		args := struct {
			Agent      string `json:"agent"`
			ThreadID   string `json:"thread_id"`
			UnreadOnly bool   `json:"unread_only"`
			MarkRead   *bool  `json:"mark_read"`
			Limit      int    `json:"limit"`
		}{}
		if err := json.Unmarshal(raw, &args); err != nil {
			return "", err
		}
		markRead := true
		if args.MarkRead != nil {
			markRead = *args.MarkRead
		}
		msgs, err := h.Read(args.Agent, args.ThreadID, args.UnreadOnly, markRead, args.Limit)
		if err != nil {
			return "", err
		}
		return mustJSON(map[string]any{"messages": msgs}), nil
	})

	srv.RegisterTool(protocol.Tool{
		Name:        "peer_unregister",
		Description: "Unregister a Collaboration Agent (e.g. at sign-off) and close any active SDK session for it.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"agent": map[string]any{"type": "string", "description": "Agent name or <repo>:<agent> id to unregister."},
			},
			"required": []string{"agent"},
		},
	}, func(_ context.Context, raw json.RawMessage) (string, error) {
		var args struct {
			Agent string `json:"agent"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return "", err
		}
		if err := h.Unregister(args.Agent); err != nil {
			return "", err
		}
		return mustJSON(map[string]any{"unregistered": args.Agent}), nil
	})
}

func mustJSON(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}
