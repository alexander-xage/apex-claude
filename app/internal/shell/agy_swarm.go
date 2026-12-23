package shell

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
)

// EventAgySwarmChanged is emitted whenever a tracked Antigravity thread's on-disk swarm changes.
const EventAgySwarmChanged = "swarm:changed"

const (
	agySwarmDefaultPollInterval = 1 * time.Second
	agySwarmMaxPosts            = 500
	agySwarmMaxScreenshots      = 20
	agySwarmMaxScreenshotBytes  = 2 << 20 // 2 MiB
	agySwarmMaxLogEntries       = 60
	agySwarmMaxLogContentRunes  = 1200
	agySwarmMaxSnippetRunes     = 140
)

var (
	agySwarmFiles = []string{"swarm.json", "members.json", "plan.json", "board.jsonl"}

	agyScreenshotLineRe  = regexp.MustCompile(`^Screenshot:\s*(.+?)\s*\|\s*(.+)$`)
	agyMentionTokenRe    = regexp.MustCompile(`@([A-Za-z0-9][A-Za-z0-9_-]*)`)
	agySwarmToolHintToks = []string{"swarm", "post_message", "read_board", "swarm_wait", "swarm_pane"}
)

// AgySwarmSnapshot is the parsed state of an Antigravity native /swarm session.
type AgySwarmSnapshot struct {
	ThreadID     string               `json:"threadId"`
	SessionID    string               `json:"sessionId"`
	SwarmID      string               `json:"swarmId"`
	Exists       bool                 `json:"exists"`
	Title        string               `json:"title"`
	Backend      string               `json:"backend,omitempty"`
	CreatedAt    string               `json:"createdAt,omitempty"`
	Live         bool                 `json:"live"`
	WorkingCount int                  `json:"workingCount"`
	WaitingCount int                  `json:"waitingCount"`
	StoppedCount int                  `json:"stoppedCount"`
	KilledCount  int                  `json:"killedCount"`
	PostCount    int                  `json:"postCount"`
	Members      []AgySwarmMember     `json:"members"`
	Plan         *AgySwarmPlan        `json:"plan,omitempty"`
	Posts        []AgySwarmPost       `json:"posts"`
	Screenshots  []AgySwarmScreenshot `json:"screenshots,omitempty"`
}

// AgySwarmMember is a single participant (coordinator or worker) in an Antigravity swarm.
type AgySwarmMember struct {
	Name            string `json:"name"`
	ConversationID  string `json:"conversationId"`
	Role            string `json:"role"`
	State           string `json:"state"`
	DesiredState    string `json:"desiredState,omitempty"`
	Phase           string `json:"phase,omitempty"`
	WakeMode        string `json:"wakeMode,omitempty"`
	Model           string `json:"model,omitempty"`
	AppliedModel    string `json:"appliedModel,omitempty"`
	DesiredModel    string `json:"desiredModel,omitempty"`
	WorkspaceMode   string `json:"workspaceMode,omitempty"`
	WaitSince       int    `json:"waitSince,omitempty"`
	LastReadSeq     int    `json:"lastReadSeq,omitempty"`
	LastPostSeq     int    `json:"lastPostSeq,omitempty"`
	LastPostTime    string `json:"lastPostTime,omitempty"`
	LastPostSnippet string `json:"lastPostSnippet,omitempty"`
	Task            string `json:"task,omitempty"`
	Killed          bool   `json:"killed"`
}

// AgySwarmGoal holds the optional plan.json goal summary.
type AgySwarmGoal struct {
	Title string `json:"title"`
	Line  string `json:"line"`
}

// AgySwarmPlanThread describes a workstream grouping inside plan.json.
type AgySwarmPlanThread struct {
	ID    string   `json:"id"`
	Title string   `json:"title"`
	Goal  string   `json:"goal"`
	Tasks []string `json:"tasks"`
}

// AgySwarmPlan is the optional plan.json metadata for an Antigravity swarm.
type AgySwarmPlan struct {
	Goal    *AgySwarmGoal        `json:"goal,omitempty"`
	Tasks   map[string]string    `json:"tasks,omitempty"`
	Threads []AgySwarmPlanThread `json:"threads,omitempty"`
}

// AgySwarmPost is a single message entry from board.jsonl.
type AgySwarmPost struct {
	Seq       int      `json:"seq"`
	Agent     string   `json:"agent"`
	Text      string   `json:"text"`
	Time      string   `json:"time,omitempty"`
	Kind      string   `json:"kind,omitempty"`
	Channel   string   `json:"channel,omitempty"`
	RequestID string   `json:"requestId,omitempty"`
	Mentions  []string `json:"mentions,omitempty"`
}

// AgySwarmScreenshot is a validated screenshot reference parsed from board.jsonl.
type AgySwarmScreenshot struct {
	Seq     int    `json:"seq"`
	Agent   string `json:"agent"`
	Path    string `json:"path"`
	Caption string `json:"caption"`
	Time    string `json:"time,omitempty"`
	DataURL string `json:"dataUrl,omitempty"`
}

// AgySwarmLogEntry is a single parsed step from a swarm member's transcript.jsonl.
type AgySwarmLogEntry struct {
	StepIndex int      `json:"stepIndex"`
	Type      string   `json:"type"`
	Status    string   `json:"status,omitempty"`
	CreatedAt string   `json:"createdAt,omitempty"`
	Model     string   `json:"model,omitempty"`
	Content   string   `json:"content,omitempty"`
	ToolNames []string `json:"toolNames,omitempty"`
}

// Raw on-disk JSON shapes.
type rawAgySwarmJSON struct {
	Version   int    `json:"version"`
	Backend   string `json:"backend"`
	SwarmID   string `json:"swarm_id"`
	CreatedAt string `json:"created_at"`
}

type rawAgyMembersJSON struct {
	Title   string                       `json:"title"`
	Members map[string]rawAgyMemberEntry `json:"members"`
}

type rawAgyMemberEntry struct {
	ConversationID string `json:"conversation_id"`
	Role           string `json:"role"`
	DesiredState   string `json:"desired_state"`
	DesiredModel   string `json:"desired_model"`
	AppliedModel   string `json:"applied_model"`
	WorkspaceMode  string `json:"workspace_mode"`
	Phase          string `json:"phase"`
	WakeMode       string `json:"wake_mode"`
	WaitSince      int    `json:"wait_since"`
	LastReadSeq    int    `json:"last_read_seq"`
	Killed         bool   `json:"killed"`
	Model          string `json:"model"`
}

type rawAgyBoardPost struct {
	Seq       int    `json:"seq"`
	Agent     string `json:"agent"`
	Text      string `json:"text"`
	Time      string `json:"time"`
	Kind      string `json:"kind"`
	Channel   string `json:"channel"`
	RequestID string `json:"request_id"`
}

type rawAgyTranscriptLine struct {
	StepIndex int             `json:"step_index"`
	Type      string          `json:"type"`
	Status    string          `json:"status"`
	CreatedAt string          `json:"created_at"`
	Model     string          `json:"model"`
	Content   json.RawMessage `json:"content"`
	ToolCalls []struct {
		Name string `json:"name"`
	} `json:"tool_calls"`
}

type agyThreadRef struct {
	threadID  string
	harness   string
	accountID string
	sessionID string
	archived  bool
}

func emptyAgySwarmSnapshot(threadID string) AgySwarmSnapshot {
	return AgySwarmSnapshot{
		ThreadID: threadID,
		Exists:   false,
		Members:  []AgySwarmMember{},
		Posts:    []AgySwarmPost{},
	}
}

func (m *SessionManager) threadAgyRef(t *thread) agyThreadRef {
	t.mu.Lock()
	defer t.mu.Unlock()
	sid := strings.TrimSpace(t.sessionID)
	if sid == "" {
		sid = strings.TrimSpace(t.lastSessionID)
	}
	return agyThreadRef{
		threadID:  t.id,
		harness:   strings.TrimSpace(t.harness),
		accountID: strings.TrimSpace(t.accountID),
		sessionID: sid,
		archived:  t.archived,
	}
}

// agyAppDataDirs resolves candidate Antigravity app-data directories for the given accountID.
func (m *SessionManager) agyAppDataDirs(accountID string) []string {
	m.regMu.RLock()
	override := slices.Clone(m.agySwarmAppDataDirs)
	harnesses := m.harnesses
	m.regMu.RUnlock()

	if len(override) > 0 {
		out := make([]string, 0, len(override))
		seen := make(map[string]struct{}, len(override))
		for _, d := range override {
			clean := filepath.Clean(strings.TrimSpace(d))
			if clean == "" || clean == "." {
				continue
			}
			if _, ok := seen[clean]; ok {
				continue
			}
			seen[clean] = struct{}{}
			out = append(out, clean)
		}
		return out
	}

	var out []string
	seen := make(map[string]struct{}, 3)
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		clean := filepath.Clean(dir)
		if _, ok := seen[clean]; ok {
			return
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}

	if harnesses != nil {
		if accDir := harnesses.resolveAccountDir("agy", accountID); accDir != "" {
			add(filepath.Join(accDir, "antigravity-cli"))
		}
		if accountID != "" {
			if activeDir := harnesses.resolveAccountDir("agy", ""); activeDir != "" {
				add(filepath.Join(activeDir, "antigravity-cli"))
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		add(filepath.Join(home, ".gemini", "antigravity-cli"))
	}
	return out
}

func isSafePathSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\")
}

func locateAgySwarmDir(appDataDirs []string, sessionID string) (appDataDir, swarmDir string, ok bool) {
	if !isSafePathSegment(sessionID) {
		return "", "", false
	}
	for _, dir := range appDataDirs {
		cand := filepath.Join(dir, "brain", sessionID, ".system_generated", "swarm")
		fi, err := os.Stat(cand)
		if err != nil || !fi.IsDir() {
			continue
		}
		for _, name := range agySwarmFiles {
			if f, err := os.Stat(filepath.Join(cand, name)); err == nil && !f.IsDir() {
				return dir, cand, true
			}
		}
	}
	return "", "", false
}

func fingerprintAgySwarm(appDataDirs []string, sessionID string) string {
	appDataDir, swarmDir, ok := locateAgySwarmDir(appDataDirs, sessionID)
	if !ok {
		return ""
	}
	var b strings.Builder
	b.WriteString(appDataDir)
	for _, name := range agySwarmFiles {
		b.WriteByte('|')
		b.WriteString(name)
		b.WriteByte(':')
		if fi, err := os.Stat(filepath.Join(swarmDir, name)); err == nil && !fi.IsDir() {
			fmt.Fprintf(&b, "%d:%d", fi.Size(), fi.ModTime().UnixNano())
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// GetAgySwarm reads the on-disk Antigravity /swarm state for a thread. Non-agy threads or threads without a swarm
// return Exists: false with a nil error.
func (m *SessionManager) GetAgySwarm(threadID string) (AgySwarmSnapshot, error) {
	t, err := m.get(threadID)
	if err != nil {
		return emptyAgySwarmSnapshot(threadID), err
	}
	ref := m.threadAgyRef(t)
	if !strings.EqualFold(ref.harness, "agy") || ref.sessionID == "" {
		return emptyAgySwarmSnapshot(threadID), nil
	}
	appDataDir, swarmDir, ok := locateAgySwarmDir(m.agyAppDataDirs(ref.accountID), ref.sessionID)
	if !ok {
		return emptyAgySwarmSnapshot(threadID), nil
	}
	snap := readAgySwarmSnapshot(ref.threadID, ref.sessionID, appDataDir, swarmDir)
	return snap, nil
}

// ListAgySwarms returns snapshots for every non-archived agy thread that currently has an on-disk swarm, sorted with
// Live swarms first, then newest CreatedAt, then highest PostCount.
func (m *SessionManager) ListAgySwarms() []AgySwarmSnapshot {
	m.regMu.RLock()
	threads := slices.Clone(m.order)
	m.regMu.RUnlock()

	out := make([]AgySwarmSnapshot, 0)
	for _, t := range threads {
		ref := m.threadAgyRef(t)
		if ref.archived || !strings.EqualFold(ref.harness, "agy") || ref.sessionID == "" {
			continue
		}
		appDataDir, swarmDir, ok := locateAgySwarmDir(m.agyAppDataDirs(ref.accountID), ref.sessionID)
		if !ok {
			continue
		}
		out = append(out, readAgySwarmSnapshot(ref.threadID, ref.sessionID, appDataDir, swarmDir))
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Live != out[j].Live {
			return out[i].Live
		}
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		if out[i].PostCount != out[j].PostCount {
			return out[i].PostCount > out[j].PostCount
		}
		return out[i].ThreadID < out[j].ThreadID
	})
	return out
}

// GetAgySwarmMemberLog reads the last 60 steps from a swarm member's transcript.jsonl.
func (m *SessionManager) GetAgySwarmMemberLog(threadID, memberName string) ([]AgySwarmLogEntry, error) {
	t, err := m.get(threadID)
	if err != nil {
		return []AgySwarmLogEntry{}, err
	}
	ref := m.threadAgyRef(t)
	if !strings.EqualFold(ref.harness, "agy") || ref.sessionID == "" {
		return []AgySwarmLogEntry{}, nil
	}
	appDataDir, swarmDir, ok := locateAgySwarmDir(m.agyAppDataDirs(ref.accountID), ref.sessionID)
	if !ok {
		return []AgySwarmLogEntry{}, nil
	}
	members, _ := readAgyMembers(filepath.Join(swarmDir, "members.json"))
	entry, found := members.Members[memberName]
	if !found {
		return []AgySwarmLogEntry{}, fmt.Errorf("unknown swarm member: %q", memberName)
	}
	cid := strings.TrimSpace(entry.ConversationID)
	if !isSafePathSegment(cid) {
		return []AgySwarmLogEntry{}, fmt.Errorf("invalid conversation id for member %q", memberName)
	}
	logPath := filepath.Join(appDataDir, "brain", cid, ".system_generated", "logs", "transcript.jsonl")
	return readAgyTranscript(logPath, agySwarmMaxLogEntries)
}

// GetAgyConversationLog reads the recent steps from an Antigravity native subagent's on-disk transcript.jsonl
// by conversationId (validated to prevent path traversal). Non-agy threads return an empty slice.
func (m *SessionManager) GetAgyConversationLog(threadID, conversationID string) ([]AgySwarmLogEntry, error) {
	t, err := m.get(threadID)
	if err != nil {
		return []AgySwarmLogEntry{}, err
	}
	ref := m.threadAgyRef(t)
	if !strings.EqualFold(ref.harness, "agy") {
		return []AgySwarmLogEntry{}, nil
	}
	cid := strings.TrimSpace(conversationID)
	if !isSafePathSegment(cid) {
		return []AgySwarmLogEntry{}, fmt.Errorf("invalid conversation id: %q", conversationID)
	}
	for _, appDataDir := range m.agyAppDataDirs(ref.accountID) {
		logPath := filepath.Join(appDataDir, "brain", cid, ".system_generated", "logs", "transcript.jsonl")
		if info, statErr := os.Stat(logPath); statErr == nil && !info.IsDir() {
			return readAgyTranscript(logPath, 80)
		}
	}
	return []AgySwarmLogEntry{}, nil
}

func isAgySwarmToolHint(toolCallID, title, kind string) bool {
	for _, s := range []string{toolCallID, title, kind} {
		if s == "" {
			continue
		}
		lower := strings.ToLower(s)
		for _, tok := range agySwarmToolHintToks {
			if strings.Contains(lower, tok) {
				return true
			}
		}
	}
	return false
}

// NotifySwarmHint wakes the swarm watcher goroutine for an immediate poll without blocking.
func (m *SessionManager) NotifySwarmHint() {
	m.regMu.RLock()
	ch := m.swarmWake
	m.regMu.RUnlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

// StartSwarmWatcher starts a background goroutine that polls non-archived agy threads for on-disk swarm changes and
// emits EventAgySwarmChanged only when a thread's swarm fingerprint changes. Safe to call multiple times.
func (m *SessionManager) StartSwarmWatcher(interval time.Duration) {
	if interval <= 0 {
		interval = agySwarmDefaultPollInterval
	}
	m.regMu.Lock()
	if m.closed || m.swarmCancel != nil {
		m.regMu.Unlock()
		return
	}
	if m.swarmWake == nil {
		m.swarmWake = make(chan struct{}, 1)
	}
	wake := m.swarmWake
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.swarmCancel = cancel
	m.swarmDone = done
	m.regMu.Unlock()

	go func() {
		defer close(done)
		prev := make(map[string]string)
		m.pollSwarms(prev)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.pollSwarms(prev)
			case <-wake:
				m.pollSwarms(prev)
			}
		}
	}()
}

// StopSwarmWatcher stops the swarm watcher goroutine if running and waits for it to exit. Safe to call multiple times.
func (m *SessionManager) StopSwarmWatcher() {
	m.regMu.Lock()
	cancel := m.swarmCancel
	done := m.swarmDone
	m.swarmCancel = nil
	m.swarmDone = nil
	m.regMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (m *SessionManager) pollSwarms(prev map[string]string) {
	m.regMu.RLock()
	if m.closed {
		m.regMu.RUnlock()
		return
	}
	threads := slices.Clone(m.order)
	m.regMu.RUnlock()

	seen := make(map[string]struct{}, len(threads))
	for _, t := range threads {
		ref := m.threadAgyRef(t)
		if ref.archived || !strings.EqualFold(ref.harness, "agy") || ref.sessionID == "" {
			continue
		}
		seen[ref.threadID] = struct{}{}
		dirs := m.agyAppDataDirs(ref.accountID)
		fp := fingerprintAgySwarm(dirs, ref.sessionID)
		oldFP, had := prev[ref.threadID]
		if !had {
			prev[ref.threadID] = fp
			if fp == "" {
				continue
			}
		} else if fp == oldFP {
			continue
		} else {
			prev[ref.threadID] = fp
		}

		if m.emitter == nil {
			continue
		}
		var snap AgySwarmSnapshot
		if appDataDir, swarmDir, ok := locateAgySwarmDir(dirs, ref.sessionID); ok {
			snap = readAgySwarmSnapshot(ref.threadID, ref.sessionID, appDataDir, swarmDir)
		} else {
			snap = emptyAgySwarmSnapshot(ref.threadID)
		}
		m.emitter.Emit(EventAgySwarmChanged, snap)
	}

	for id := range prev {
		if _, ok := seen[id]; !ok {
			delete(prev, id)
		}
	}
}

func readAgySwarmSnapshot(threadID, sessionID, appDataDir, swarmDir string) AgySwarmSnapshot {
	snap := AgySwarmSnapshot{
		ThreadID:  threadID,
		SessionID: sessionID,
		Exists:    true,
		Members:   []AgySwarmMember{},
		Posts:     []AgySwarmPost{},
	}

	if data, err := os.ReadFile(filepath.Join(swarmDir, "swarm.json")); err == nil {
		var raw rawAgySwarmJSON
		if json.Unmarshal(data, &raw) == nil {
			snap.SwarmID = strings.TrimSpace(raw.SwarmID)
			snap.Backend = strings.TrimSpace(raw.Backend)
			snap.CreatedAt = strings.TrimSpace(raw.CreatedAt)
		}
	}

	rawMembers, _ := readAgyMembers(filepath.Join(swarmDir, "members.json"))
	snap.Title = strings.TrimSpace(rawMembers.Title)

	plan := readAgyPlan(filepath.Join(swarmDir, "plan.json"))
	snap.Plan = plan

	// Build member lookup map and normalized slice.
	memberByName := make(map[string]int, len(rawMembers.Members))
	knownNames := make(map[string]string, len(rawMembers.Members))
	groupPrefixes := make(map[string]struct{})
	hasNonCoordAlive := false

	for name, rm := range rawMembers.Members {
		state := normalizeAgyMemberState(rm)
		switch state {
		case "working":
			snap.WorkingCount++
		case "waiting":
			snap.WaitingCount++
		case "stopped":
			snap.StoppedCount++
		case "killed":
			snap.KilledCount++
		}
		isCoord := isCoordinatorMember(name, rm.Role)
		if !isCoord && state != "killed" {
			hasNonCoordAlive = true
		}
		task := ""
		if plan != nil && plan.Tasks != nil {
			task = plan.Tasks[name]
		}
		member := AgySwarmMember{
			Name:           name,
			ConversationID: strings.TrimSpace(rm.ConversationID),
			Role:           strings.TrimSpace(rm.Role),
			State:          state,
			DesiredState:   strings.TrimSpace(rm.DesiredState),
			Phase:          strings.TrimSpace(rm.Phase),
			WakeMode:       strings.TrimSpace(rm.WakeMode),
			Model:          strings.TrimSpace(rm.Model),
			AppliedModel:   strings.TrimSpace(rm.AppliedModel),
			DesiredModel:   strings.TrimSpace(rm.DesiredModel),
			WorkspaceMode:  strings.TrimSpace(rm.WorkspaceMode),
			WaitSince:      rm.WaitSince,
			LastReadSeq:    rm.LastReadSeq,
			Task:           task,
			Killed:         rm.Killed,
		}
		snap.Members = append(snap.Members, member)
		knownNames[strings.ToLower(name)] = name
		if base, ok := numberedGroupPrefix(name); ok {
			groupPrefixes[strings.ToLower(base)] = struct{}{}
		}
	}

	sort.Slice(snap.Members, func(i, j int) bool {
		ci := isCoordinatorMember(snap.Members[i].Name, snap.Members[i].Role)
		cj := isCoordinatorMember(snap.Members[j].Name, snap.Members[j].Role)
		if ci != cj {
			return ci
		}
		pi := agyMemberStateOrder(snap.Members[i].State)
		pj := agyMemberStateOrder(snap.Members[j].State)
		if pi != pj {
			return pi < pj
		}
		return snap.Members[i].Name < snap.Members[j].Name
	})

	for i := range snap.Members {
		memberByName[snap.Members[i].Name] = i
	}

	snap.Live = snap.WorkingCount > 0 || hasNonCoordAlive

	allPosts := readAgyBoardPosts(filepath.Join(swarmDir, "board.jsonl"), knownNames, groupPrefixes)
	snap.PostCount = len(allPosts)

	var screenshots []AgySwarmScreenshot
	for _, p := range allPosts {
		if idx, ok := memberByName[p.Agent]; ok {
			if p.Seq >= snap.Members[idx].LastPostSeq {
				snap.Members[idx].LastPostSeq = p.Seq
				snap.Members[idx].LastPostTime = p.Time
				snap.Members[idx].LastPostSnippet = truncateSnippet(p.Text, agySwarmMaxSnippetRunes)
			}
			cid := snap.Members[idx].ConversationID
			if isSafePathSegment(cid) {
				shots := extractAgyScreenshots(p, appDataDir, cid)
				screenshots = append(screenshots, shots...)
			}
		}
	}

	if len(allPosts) > agySwarmMaxPosts {
		allPosts = allPosts[len(allPosts)-agySwarmMaxPosts:]
	}
	snap.Posts = allPosts

	if len(screenshots) > agySwarmMaxScreenshots {
		screenshots = screenshots[len(screenshots)-agySwarmMaxScreenshots:]
	}
	if len(screenshots) > 0 {
		snap.Screenshots = screenshots
	}

	return snap
}

func readAgyMembers(path string) (rawAgyMembersJSON, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return rawAgyMembersJSON{}, false
	}
	var raw rawAgyMembersJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return rawAgyMembersJSON{}, false
	}
	return raw, true
}

func readAgyPlan(path string) *AgySwarmPlan {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var plan AgySwarmPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		return nil
	}
	if plan.Goal == nil && len(plan.Tasks) == 0 && len(plan.Threads) == 0 {
		return nil
	}
	return &plan
}

func readAgyBoardPosts(path string, knownNames map[string]string, groupPrefixes map[string]struct{}) []AgySwarmPost {
	f, err := os.Open(path)
	if err != nil {
		return []AgySwarmPost{}
	}
	defer f.Close()

	posts := make([]AgySwarmPost, 0)
	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var raw rawAgyBoardPost
			if json.Unmarshal(trimmed, &raw) == nil {
				posts = append(posts, AgySwarmPost{
					Seq:       raw.Seq,
					Agent:     raw.Agent,
					Text:      raw.Text,
					Time:      raw.Time,
					Kind:      raw.Kind,
					Channel:   raw.Channel,
					RequestID: raw.RequestID,
					Mentions:  extractAgyMentions(raw.Text, knownNames, groupPrefixes),
				})
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			break
		}
	}

	sort.SliceStable(posts, func(i, j int) bool {
		return posts[i].Seq < posts[j].Seq
	})
	return posts
}

func normalizeAgyMemberState(rm rawAgyMemberEntry) string {
	if rm.Killed || strings.EqualFold(rm.Phase, "KILLED") || strings.EqualFold(rm.DesiredState, "KILLED") {
		return "killed"
	}
	if strings.EqualFold(rm.Phase, "STOPPED") || strings.EqualFold(rm.DesiredState, "STOPPED") {
		return "stopped"
	}
	if strings.EqualFold(rm.WakeMode, "working") {
		return "working"
	}
	return "waiting"
}

func isCoordinatorMember(name, role string) bool {
	return strings.EqualFold(name, "coordinator") || strings.EqualFold(role, "coordinator")
}

func agyMemberStateOrder(state string) int {
	switch state {
	case "working":
		return 0
	case "waiting":
		return 1
	case "stopped":
		return 2
	case "killed":
		return 3
	default:
		return 4
	}
}

func numberedGroupPrefix(name string) (string, bool) {
	idx := strings.LastIndexByte(name, '-')
	if idx <= 0 || idx == len(name)-1 {
		return "", false
	}
	suffix := name[idx+1:]
	for _, r := range suffix {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return name[:idx], true
}

func extractAgyMentions(text string, knownNames map[string]string, groupPrefixes map[string]struct{}) []string {
	if !strings.ContainsRune(text, '@') {
		return nil
	}
	matches := agyMentionTokenRe.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return nil
	}
	var out []string
	seen := make(map[string]struct{})
	for _, m := range matches {
		atIdx := m[0]
		if atIdx > 0 {
			// Reject tokens preceded by word/email characters (e.g. user@example.com or a.b@domain).
			var prev rune
			if text[atIdx-1] < 0x80 {
				prev = rune(text[atIdx-1])
			} else {
				prev = lastRuneBefore(text, atIdx)
			}
			if unicode.IsLetter(prev) || unicode.IsDigit(prev) || prev == '.' || prev == '_' || prev == '+' {
				continue
			}
		}
		tok := text[m[2]:m[3]]
		lower := strings.ToLower(tok)
		var resolved string
		if lower == "all" {
			resolved = "all"
		} else if canon, ok := knownNames[lower]; ok {
			resolved = canon
		} else if _, ok := groupPrefixes[lower]; ok {
			resolved = lower
		} else {
			continue
		}
		if _, dup := seen[resolved]; dup {
			continue
		}
		seen[resolved] = struct{}{}
		out = append(out, resolved)
	}
	return out
}

func lastRuneBefore(s string, idx int) rune {
	var last rune
	for _, r := range s[:idx] {
		last = r
	}
	return last
}

func truncateSnippet(s string, maxRunes int) string {
	collapsed := strings.Join(strings.Fields(s), " ")
	if collapsed == "" || maxRunes <= 0 {
		return collapsed
	}
	runes := []rune(collapsed)
	if len(runes) <= maxRunes {
		return collapsed
	}
	if maxRunes <= 1 {
		return "…"
	}
	return strings.TrimSpace(string(runes[:maxRunes-1])) + "…"
}

func extractAgyScreenshots(post AgySwarmPost, appDataDir, conversationID string) []AgySwarmScreenshot {
	if !strings.Contains(post.Text, "Screenshot:") {
		return nil
	}
	brainRoot := filepath.Clean(filepath.Join(appDataDir, "brain", conversationID))
	rootReal := brainRoot
	if eval, err := filepath.EvalSymlinks(brainRoot); err == nil {
		rootReal = eval
	}

	var out []AgySwarmScreenshot
	for _, line := range strings.Split(post.Text, "\n") {
		line = strings.TrimSpace(line)
		m := agyScreenshotLineRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		rawPath := strings.TrimSpace(m[1])
		caption := strings.TrimSpace(m[2])
		if rawPath == "" || !filepath.IsAbs(rawPath) || slices.Contains(strings.Split(filepath.ToSlash(rawPath), "/"), "..") {
			continue
		}
		cleanPath := filepath.Clean(rawPath)
		mime, ok := agyImageMIME(cleanPath)
		if !ok {
			continue
		}
		if !isPathWithinRoot(cleanPath, brainRoot) {
			continue
		}
		resolved := cleanPath
		if eval, err := filepath.EvalSymlinks(cleanPath); err == nil {
			resolved = eval
		}
		if !isPathWithinRoot(resolved, rootReal) {
			continue
		}
		shot := AgySwarmScreenshot{
			Seq:     post.Seq,
			Agent:   post.Agent,
			Path:    resolved,
			Caption: caption,
			Time:    post.Time,
		}
		if fi, err := os.Stat(resolved); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 && fi.Size() <= agySwarmMaxScreenshotBytes {
			if data, err := os.ReadFile(resolved); err == nil {
				shot.DataURL = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
			}
		}
		out = append(out, shot)
	}
	return out
}

func isPathWithinRoot(candidate, root string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil || rel == "." || rel == ".." {
		return false
	}
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func agyImageMIME(path string) (string, bool) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".webp":
		return "image/webp", true
	case ".gif":
		return "image/gif", true
	default:
		return "", false
	}
}

func readAgyTranscript(path string, maxEntries int) ([]AgySwarmLogEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []AgySwarmLogEntry{}, nil
		}
		return []AgySwarmLogEntry{}, err
	}
	defer f.Close()

	entries := make([]AgySwarmLogEntry, 0)
	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var raw rawAgyTranscriptLine
			if json.Unmarshal(trimmed, &raw) == nil {
				entry := AgySwarmLogEntry{
					StepIndex: raw.StepIndex,
					Type:      raw.Type,
					Status:    raw.Status,
					CreatedAt: raw.CreatedAt,
					Model:     raw.Model,
					Content:   decodeTranscriptContent(raw.Content, agySwarmMaxLogContentRunes),
				}
				if len(raw.ToolCalls) > 0 {
					names := make([]string, 0, len(raw.ToolCalls))
					for _, tc := range raw.ToolCalls {
						if n := strings.TrimSpace(tc.Name); n != "" {
							names = append(names, n)
						}
					}
					if len(names) > 0 {
						entry.ToolNames = names
					}
				}
				entries = append(entries, entry)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			break
		}
	}

	if maxEntries > 0 && len(entries) > maxEntries {
		entries = entries[len(entries)-maxEntries:]
	}
	return entries, nil
}

func decodeTranscriptContent(raw json.RawMessage, maxRunes int) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) != nil {
		s = string(trimmed)
	}
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}
