package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"apex/app/internal/acp"
)

// EventModelsChanged broadcasts updated Model Repository snapshots across open windows.
const EventModelsChanged = "models:changed"

var (
	ErrEmptyModelID      = errors.New("model id cannot be empty")
	ErrEffortOnlyModelID = errors.New("effort level cannot be registered as a model")
)

// ModelSource identifies where a registered model entry originated.
// Models are never curated or seeded: only live ACP discovery ("acp") and explicit user entries ("custom") exist.
type ModelSource string

const (
	ModelSourceACP    ModelSource = "acp"    // live-reported by ACP session/new availableModels
	ModelSourceCustom ModelSource = "custom" // user-registered custom model
)

// RegisteredModel is one deduplicated base model entry under an account in the Model Repository.
// Effort-level variants reported by an ACP (e.g. "gemini-4-neon-high", "Gemini 4 Neon (Medium)") are folded into
// a single RegisteredModel with its discovered Efforts slice. Enabled controls whether ApexCode offers the model.
type RegisteredModel struct {
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	Source  ModelSource `json:"source"`
	Enabled bool        `json:"enabled"`
	Efforts []string    `json:"efforts,omitempty"`
	SeenAt  string      `json:"seenAt,omitempty"`
}

// ProviderModelCatalog holds one signed-in account's discovered and custom models plus probe/drift metadata.
type ProviderModelCatalog struct {
	HarnessID      string            `json:"harnessId"`
	AccountID      string            `json:"accountId,omitempty"`
	AccountLabel   string            `json:"accountLabel,omitempty"`
	Name           string            `json:"name"`
	Badge          string            `json:"badge"`
	CurrentModelID string            `json:"currentModelId,omitempty"`
	LastProbedAt   string            `json:"lastProbedAt,omitempty"`
	ProbeError     string            `json:"probeError,omitempty"`
	DriftDetected  bool              `json:"driftDetected,omitempty"`
	DriftSummary   string            `json:"driftSummary,omitempty"`
	Models         []RegisteredModel `json:"models"`
}

// ModelRepositorySnapshot is the persisted and wire-exposed Model Repository (<stateDir>/models.json).
// Providers holds each provider's active-account catalog (used by Launcher and Per-ACP Settings); Accounts holds
// every account-scoped catalog.
type ModelRepositorySnapshot struct {
	Version   int                    `json:"version"`
	Path      string                 `json:"path"`
	UpdatedAt string                 `json:"updatedAt,omitempty"`
	Providers []ProviderModelCatalog `json:"providers"`
	Accounts  []ProviderModelCatalog `json:"accounts,omitempty"`
}

type persistedModelRepo struct {
	Version   int                             `json:"version"`
	UpdatedAt string                          `json:"updatedAt,omitempty"`
	Accounts  map[string]ProviderModelCatalog `json:"accounts"`
}

func accountCatalogKey(harnessID, accountID string) string {
	return strings.TrimSpace(harnessID) + ":" + strings.TrimSpace(accountID)
}

var effortRank = map[string]int{
	"low":    1,
	"medium": 2,
	"high":   3,
	"xhigh":  4,
	"max":    5,
}

func sortEfforts(efforts []string) []string {
	if len(efforts) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(efforts))
	out := make([]string, 0, len(efforts))
	for _, raw := range efforts {
		e := NormalizeEffort(raw)
		if e == "" || seen[e] {
			continue
		}
		seen[e] = true
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b string) int {
		ra, rb := effortRank[a], effortRank[b]
		if ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	})
	return out
}

// isEffortOnly returns true if s is purely an effort/thinking modifier rather than a real model identifier.
func isEffortOnly(s string) bool {
	trimmed := strings.TrimSpace(strings.Trim(s, "()[]{}:-_ "))
	if trimmed == "" {
		return true
	}
	if NormalizeEffort(trimmed) != "" {
		return true
	}
	switch strings.ToLower(trimmed) {
	case "default", "auto", "thinking", "minimal", "none", "effort", "standard", "fast":
		return true
	default:
		return false
	}
}

// stripEffortLabel removes trailing effort qualifiers from a display name or model ID and returns (base, effort).
func stripEffortLabel(raw string) (string, string) {
	base, effort := SplitModelAndEffort(raw, "")
	for _, suffix := range []string{"(thinking)", "(minimal)", "-thinking", "_thinking", ":thinking"} {
		lower := strings.ToLower(base)
		if strings.HasSuffix(lower, suffix) {
			trimmed := strings.TrimSpace(base[:len(base)-len(suffix)])
			if trimmed != "" {
				base = trimmed
			}
		}
	}
	if effort == "" {
		if idx := strings.LastIndex(base, "_"); idx > 0 {
			if e := NormalizeEffort(base[idx+1:]); e != "" {
				if prefix := strings.TrimSpace(base[:idx]); prefix != "" {
					base, effort = prefix, e
				}
			}
		}
	}
	return strings.TrimSpace(base), effort
}

// scanACPModels normalizes raw ACP SessionModelState entries, filtering out effort-only entries and folding
// effort-level variants (e.g. gemini-4-neon-high / gemini-4-neon-low) into a single base RegisteredModel with Efforts.
func scanACPModels(state *acp.SessionModelState, nowStr string) ([]RegisteredModel, string) {
	if state == nil {
		return nil, ""
	}
	currentBase := ""
	if cur := strings.TrimSpace(state.CurrentModelID); cur != "" {
		base, _ := stripEffortLabel(cur)
		if !isEffortOnly(base) {
			currentBase = base
		}
	}

	type grouped struct {
		model   RegisteredModel
		efforts map[string]bool
	}
	var order []string
	byKey := map[string]*grouped{}

	addEntry := func(rawID, rawName string) {
		rawID = strings.TrimSpace(rawID)
		rawName = strings.TrimSpace(rawName)
		if rawID == "" || isEffortOnly(rawID) {
			return
		}
		baseID, idEffort := stripEffortLabel(rawID)
		if baseID == "" || isEffortOnly(baseID) {
			return
		}
		baseName, nameEffort := stripEffortLabel(rawName)
		if baseName == "" || isEffortOnly(baseName) {
			baseName = baseID
		}
		effort := idEffort
		if effort == "" {
			effort = nameEffort
		}

		key := strings.ToLower(baseID)
		g, exists := byKey[key]
		if !exists {
			g = &grouped{
				model: RegisteredModel{
					ID:      baseID,
					Name:    baseName,
					Source:  ModelSourceACP,
					Enabled: true,
					SeenAt:  nowStr,
				},
				efforts: map[string]bool{},
			}
			byKey[key] = g
			order = append(order, key)
		} else if g.model.Name == g.model.ID && baseName != baseID {
			g.model.Name = baseName
		}
		if effort != "" {
			g.efforts[effort] = true
		}
	}

	for _, mi := range state.AvailableModels {
		addEntry(mi.ModelID, mi.Name)
	}
	if cur := strings.TrimSpace(state.CurrentModelID); cur != "" {
		addEntry(cur, "")
	}

	out := make([]RegisteredModel, 0, len(order))
	for _, key := range order {
		g := byKey[key]
		if len(g.efforts) > 0 {
			effList := make([]string, 0, len(g.efforts))
			for e := range g.efforts {
				effList = append(effList, e)
			}
			g.model.Efforts = sortEfforts(effList)
		}
		out = append(out, g.model)
	}
	return out, currentBase
}

func (m *HarnessManager) modelsRepoPath() string {
	if m.stateDir == "" {
		return ""
	}
	return filepath.Join(m.stateDir, "models.json")
}

func (m *HarnessManager) loadModelRepoLocked() persistedModelRepo {
	repo := persistedModelRepo{
		Version:  2,
		Accounts: map[string]ProviderModelCatalog{},
	}
	path := m.modelsRepoPath()
	if path == "" {
		return repo
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return repo
	}
	var parsed persistedModelRepo
	if err := json.Unmarshal(data, &parsed); err != nil {
		return repo
	}
	if parsed.Accounts == nil {
		parsed.Accounts = map[string]ProviderModelCatalog{}
	}
	if parsed.Version <= 0 {
		parsed.Version = 2
	}
	return parsed
}

func (m *HarnessManager) saveModelRepoLocked(repo persistedModelRepo) error {
	path := m.modelsRepoPath()
	if path == "" {
		return nil
	}
	repo.Version = 2
	repo.UpdatedAt = m.now().UTC().Format(time.RFC3339)
	return writeAtomicJSON(path, repo)
}

func (m *HarnessManager) resolveAccountForModelsLocked(harnessID, accountID string) (string, string) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		accountID = strings.TrimSpace(m.activeAccounts[harnessID])
	}
	for _, acc := range m.accounts {
		if acc.Harness == harnessID && (accountID == "" || acc.ID == accountID) {
			return acc.ID, acc.Label
		}
	}
	return accountID, ""
}

func buildAccountCatalog(spec harnessSpec, accountID, accountLabel string, saved ProviderModelCatalog, hasSaved bool) ProviderModelCatalog {
	cat := ProviderModelCatalog{
		HarnessID:    spec.id,
		AccountID:    accountID,
		AccountLabel: accountLabel,
		Name:         spec.name,
		Badge:        spec.badge,
		Models:       []RegisteredModel{},
	}
	if hasSaved {
		cat.CurrentModelID = saved.CurrentModelID
		cat.LastProbedAt = saved.LastProbedAt
		cat.ProbeError = saved.ProbeError
		cat.DriftDetected = saved.DriftDetected
		cat.DriftSummary = saved.DriftSummary
		for _, rm := range saved.Models {
			if rm.Source != ModelSourceACP && rm.Source != ModelSourceCustom {
				continue
			}
			if isEffortOnly(rm.ID) {
				continue
			}
			rm.Efforts = sortEfforts(rm.Efforts)
			cat.Models = append(cat.Models, rm)
		}
	}
	return cat
}

// ListModels returns the current Model Repository snapshot: each provider's active-account catalog plus every
// per-account catalog.
func (m *HarnessManager) ListModels() ModelRepositorySnapshot {
	m.mu.Lock()
	repo := m.loadModelRepoLocked()
	path := m.modelsRepoPath()
	activeByHarness := make(map[string]struct{ id, label string }, len(managedHarnessSpecs))
	for _, spec := range managedHarnessSpecs {
		id, label := m.resolveAccountForModelsLocked(spec.id, "")
		activeByHarness[spec.id] = struct{ id, label string }{id: id, label: label}
	}
	allAccounts := slices.Clone(m.accounts)
	m.mu.Unlock()

	providers := make([]ProviderModelCatalog, 0, len(managedHarnessSpecs))
	for _, spec := range managedHarnessSpecs {
		act := activeByHarness[spec.id]
		key := accountCatalogKey(spec.id, act.id)
		saved, ok := repo.Accounts[key]
		providers = append(providers, buildAccountCatalog(spec, act.id, act.label, saved, ok))
	}

	accounts := make([]ProviderModelCatalog, 0, len(allAccounts))
	for _, acc := range allAccounts {
		spec, ok := findHarnessSpec(acc.Harness)
		if !ok {
			continue
		}
		key := accountCatalogKey(spec.id, acc.ID)
		saved, hasSaved := repo.Accounts[key]
		accounts = append(accounts, buildAccountCatalog(spec, acc.ID, acc.Label, saved, hasSaved))
	}

	return ModelRepositorySnapshot{
		Version:   2,
		Path:      path,
		UpdatedAt: repo.UpdatedAt,
		Providers: providers,
		Accounts:  accounts,
	}
}

func (m *HarnessManager) emitModels() {
	if m.emitter != nil {
		m.emitter.Emit(EventModelsChanged, m.ListModels())
	}
}

func findHarnessSpec(id string) (harnessSpec, bool) {
	for _, s := range managedHarnessSpecs {
		if s.id == id {
			return s, true
		}
	}
	return harnessSpec{}, false
}

type noopACPHandler struct{}

func (noopACPHandler) SessionUpdate(acp.SessionNotification) {}
func (noopACPHandler) RequestPermission(context.Context, acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	return acp.RequestPermissionResponse{Outcome: acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}}, nil
}

// defaultProbeProviderModels launches the ACP harness briefly (initialize + session/new) to read its reported
// availableModels and configOptions (model / thought_level).
func defaultProbeProviderModels(ctx context.Context, cfg acp.AgentConfig) (*acp.SessionModelState, error) {
	tmpDir, err := os.MkdirTemp("", "apexcode-model-probe-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	client, err := acp.Start(cfg, tmpDir, noopACPHandler{})
	if err != nil {
		return nil, err
	}
	defer client.Close()

	initResp, err := client.Initialize(ctx, ClientInfo)
	if err != nil {
		return nil, err
	}
	sess, err := client.NewSession(ctx, tmpDir)
	if err != nil {
		return nil, err
	}
	if initResp.SupportsSessionClose() && sess.SessionID != "" {
		closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = client.CloseSession(closeCtx, sess.SessionID)
		cancel()
	}
	return mergeConfigOptionModels(sess.Models, sess.ConfigOptions), nil
}

// mergeConfigOptionModels extracts model and effort choices from ACP configOptions when legacy sess.Models is absent
// or incomplete.
func mergeConfigOptionModels(models *acp.SessionModelState, opts []acp.ConfigOption) *acp.SessionModelState {
	var modelOpt *acp.ConfigOption
	var effortOpt *acp.ConfigOption
	for i := range opts {
		cat := strings.ToLower(strings.TrimSpace(opts[i].Category))
		id := strings.ToLower(strings.TrimSpace(opts[i].ID))
		if modelOpt == nil && (cat == "model" || id == "model") {
			modelOpt = &opts[i]
		}
		if effortOpt == nil && (cat == "thought_level" || id == "thought_level" || id == "effort") {
			effortOpt = &opts[i]
		}
	}
	if modelOpt == nil {
		return models
	}
	out := &acp.SessionModelState{}
	if models != nil {
		out.CurrentModelID = models.CurrentModelID
		out.AvailableModels = append([]acp.ModelInfo(nil), models.AvailableModels...)
	}
	if out.CurrentModelID == "" && modelOpt.CurrentValue != "" {
		out.CurrentModelID = modelOpt.CurrentValue
	}
	seen := make(map[string]bool, len(out.AvailableModels))
	for _, m := range out.AvailableModels {
		seen[strings.ToLower(strings.TrimSpace(m.ModelID))] = true
	}
	var efforts []string
	if effortOpt != nil {
		for _, v := range effortOpt.Options {
			if e := NormalizeEffort(v.Value); e != "" {
				efforts = append(efforts, e)
			}
		}
	}
	for _, v := range modelOpt.Options {
		val := strings.TrimSpace(v.Value)
		if val == "" || seen[strings.ToLower(val)] {
			continue
		}
		name := strings.TrimSpace(v.Name)
		if name == "" {
			name = val
		}
		out.AvailableModels = append(out.AvailableModels, acp.ModelInfo{ModelID: val, Name: name})
		seen[strings.ToLower(val)] = true
		for _, e := range efforts {
			variantID := val + ":" + e
			if !seen[strings.ToLower(variantID)] {
				out.AvailableModels = append(out.AvailableModels, acp.ModelInfo{ModelID: variantID, Name: name})
				seen[strings.ToLower(variantID)] = true
			}
		}
	}
	return out
}

// StartModelDiscovery starts a background goroutine that automatically probes signed-in accounts of installed ACP
// providers on startup and on a repeating timer. Passing interval <= 0 disables periodic discovery.
func (m *HarnessManager) StartModelDiscovery(interval time.Duration) {
	if interval <= 0 {
		return
	}
	m.mu.Lock()
	if m.discoveryCancel != nil {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.discoveryCancel = cancel
	m.discoveryDone = done
	m.mu.Unlock()

	go func() {
		defer close(done)
		initTimer := time.NewTimer(1500 * time.Millisecond)
		select {
		case <-ctx.Done():
			initTimer.Stop()
			return
		case <-initTimer.C:
			_, _ = m.DiscoverModels(ctx, "", "")
		}

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = m.DiscoverModels(ctx, "", "")
			}
		}
	}()
}

// StopModelDiscovery stops the background automatic model discovery goroutine if running.
func (m *HarnessManager) StopModelDiscovery() {
	m.mu.Lock()
	cancel := m.discoveryCancel
	done := m.discoveryDone
	m.discoveryCancel = nil
	m.discoveryDone = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

type probeTarget struct {
	spec         harnessSpec
	accountID    string
	accountLabel string
}

// DiscoverModels probes one account (or all signed-in accounts of installed providers when harnessID == "") for live
// ACP-reported models, folds effort-level variants into base models, preserves user enable/disable checkboxes, records
// drift relative to prior probes, persists <stateDir>/models.json, and emits EventModelsChanged.
func (m *HarnessManager) DiscoverModels(ctx context.Context, harnessID, accountID string) (ModelRepositorySnapshot, error) {
	harnessID = strings.TrimSpace(harnessID)
	accountID = strings.TrimSpace(accountID)

	var targets []probeTarget
	if harnessID == "" {
		// Discover across every signed-in/API-key account of installed harnesses (or active account if none).
		statuses := m.ListHarnesses()
		for _, st := range statuses {
			if !st.Installed {
				continue
			}
			spec, ok := findHarnessSpec(st.ID)
			if !ok {
				continue
			}
			addedAny := false
			for _, acc := range st.Accounts {
				if acc.AuthStatus == "ready" || acc.HasAPIKey {
					targets = append(targets, probeTarget{spec: spec, accountID: acc.ID, accountLabel: acc.Label})
					addedAny = true
				}
			}
			if !addedAny && len(st.Accounts) == 0 {
				targets = append(targets, probeTarget{spec: spec})
			}
		}
	} else {
		spec, ok := findHarnessSpec(harnessID)
		if !ok {
			return ModelRepositorySnapshot{}, fmt.Errorf("%w: %q", ErrUnknownHarness, harnessID)
		}
		m.mu.Lock()
		resolvedID, resolvedLabel := m.resolveAccountForModelsLocked(spec.id, accountID)
		m.mu.Unlock()
		targets = []probeTarget{{spec: spec, accountID: resolvedID, accountLabel: resolvedLabel}}
	}

	probeFn := m.probeModels
	if probeFn == nil {
		probeFn = defaultProbeProviderModels
	}

	for _, tgt := range targets {
		if ctx.Err() != nil {
			break
		}
		cfg, err := m.ResolveLaunch(tgt.spec.id, tgt.accountID)
		if err != nil {
			if harnessID == "" {
				continue
			}
			m.recordProbeError(tgt, err)
			continue
		}
		probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		modelsState, probeErr := probeFn(probeCtx, cfg)
		cancel()
		if probeErr != nil {
			m.recordProbeError(tgt, probeErr)
			continue
		}
		m.recordProbeSuccess(tgt, modelsState)
	}

	m.emitModels()
	return m.ListModels(), nil
}

func (m *HarnessManager) recordProbeError(tgt probeTarget, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	repo := m.loadModelRepoLocked()
	key := accountCatalogKey(tgt.spec.id, tgt.accountID)
	cat := buildAccountCatalog(tgt.spec, tgt.accountID, tgt.accountLabel, repo.Accounts[key], repo.Accounts[key].HarnessID != "")
	cat.LastProbedAt = m.now().UTC().Format(time.RFC3339)
	cat.ProbeError = err.Error()
	repo.Accounts[key] = cat
	_ = m.saveModelRepoLocked(repo)
}

func (m *HarnessManager) recordProbeSuccess(tgt probeTarget, state *acp.SessionModelState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	repo := m.loadModelRepoLocked()
	key := accountCatalogKey(tgt.spec.id, tgt.accountID)
	prev, hasPrev := repo.Accounts[key]
	nowStr := m.now().UTC().Format(time.RFC3339)

	prevACP := map[string]bool{}
	prevEnabled := map[string]bool{}
	var customModels []RegisteredModel
	if hasPrev {
		for _, rm := range prev.Models {
			lk := strings.ToLower(rm.ID)
			prevEnabled[lk] = rm.Enabled
			switch rm.Source {
			case ModelSourceACP:
				prevACP[lk] = true
			case ModelSourceCustom:
				if !isEffortOnly(rm.ID) {
					customModels = append(customModels, rm)
				}
			}
		}
	}

	discovered, currentBaseID := scanACPModels(state, nowStr)
	newACP := make(map[string]bool, len(discovered))
	for i := range discovered {
		lk := strings.ToLower(discovered[i].ID)
		newACP[lk] = true
		// Preserve user's prior enable/disable checkbox state across subsequent probes.
		if priorEnabled, hadPrior := prevEnabled[lk]; hadPrior {
			discovered[i].Enabled = priorEnabled
		}
	}

	driftDetected := false
	driftSummary := ""
	if len(prevACP) > 0 && len(newACP) > 0 {
		added, removed := 0, 0
		for id := range newACP {
			if !prevACP[id] {
				added++
			}
		}
		for id := range prevACP {
			if !newACP[id] {
				removed++
			}
		}
		if added > 0 || removed > 0 {
			driftDetected = true
			driftSummary = fmt.Sprintf("+%d / -%d models since prior probe", added, removed)
		}
	}

	finalModels := make([]RegisteredModel, 0, len(discovered)+len(customModels))
	finalModels = append(finalModels, discovered...)
	for _, cm := range customModels {
		if !newACP[strings.ToLower(cm.ID)] {
			finalModels = append(finalModels, cm)
		}
	}

	repo.Accounts[key] = ProviderModelCatalog{
		HarnessID:      tgt.spec.id,
		AccountID:      tgt.accountID,
		AccountLabel:   tgt.accountLabel,
		Name:           tgt.spec.name,
		Badge:          tgt.spec.badge,
		CurrentModelID: currentBaseID,
		LastProbedAt:   nowStr,
		ProbeError:     "",
		DriftDetected:  driftDetected,
		DriftSummary:   driftSummary,
		Models:         finalModels,
	}
	_ = m.saveModelRepoLocked(repo)
}

// SetModelEnabled toggles whether ApexCode may use modelID for (harnessID, accountID).
func (m *HarnessManager) SetModelEnabled(harnessID, accountID, modelID string, enabled bool) (ModelRepositorySnapshot, error) {
	spec, ok := findHarnessSpec(strings.TrimSpace(harnessID))
	if !ok {
		return ModelRepositorySnapshot{}, fmt.Errorf("%w: %q", ErrUnknownHarness, harnessID)
	}
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return ModelRepositorySnapshot{}, ErrEmptyModelID
	}

	m.mu.Lock()
	resolvedID, resolvedLabel := m.resolveAccountForModelsLocked(spec.id, accountID)
	repo := m.loadModelRepoLocked()
	key := accountCatalogKey(spec.id, resolvedID)
	cat := buildAccountCatalog(spec, resolvedID, resolvedLabel, repo.Accounts[key], repo.Accounts[key].HarnessID != "")
	for i := range cat.Models {
		if strings.EqualFold(cat.Models[i].ID, modelID) {
			cat.Models[i].Enabled = enabled
			break
		}
	}
	repo.Accounts[key] = cat
	err := m.saveModelRepoLocked(repo)
	m.mu.Unlock()
	if err != nil {
		return ModelRepositorySnapshot{}, err
	}
	m.emitModels()
	return m.ListModels(), nil
}

// AddCustomModel registers a user-supplied model ID under (harnessID, accountID) in <stateDir>/models.json.
func (m *HarnessManager) AddCustomModel(harnessID, accountID, modelID, name string) (ModelRepositorySnapshot, error) {
	spec, ok := findHarnessSpec(strings.TrimSpace(harnessID))
	if !ok {
		return ModelRepositorySnapshot{}, fmt.Errorf("%w: %q", ErrUnknownHarness, harnessID)
	}
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return ModelRepositorySnapshot{}, ErrEmptyModelID
	}
	if isEffortOnly(modelID) {
		return ModelRepositorySnapshot{}, fmt.Errorf("%w: %q", ErrEffortOnlyModelID, modelID)
	}
	baseID, effort := stripEffortLabel(modelID)
	if baseID == "" || isEffortOnly(baseID) {
		return ModelRepositorySnapshot{}, fmt.Errorf("%w: %q", ErrEffortOnlyModelID, modelID)
	}
	baseName, _ := stripEffortLabel(strings.TrimSpace(name))
	if baseName == "" || isEffortOnly(baseName) {
		baseName = baseID
	}

	m.mu.Lock()
	resolvedID, resolvedLabel := m.resolveAccountForModelsLocked(spec.id, accountID)
	repo := m.loadModelRepoLocked()
	key := accountCatalogKey(spec.id, resolvedID)
	cat := buildAccountCatalog(spec, resolvedID, resolvedLabel, repo.Accounts[key], repo.Accounts[key].HarnessID != "")
	nowStr := m.now().UTC().Format(time.RFC3339)
	replaced := false
	for i := range cat.Models {
		if strings.EqualFold(cat.Models[i].ID, baseID) {
			cat.Models[i].Name = baseName
			cat.Models[i].Enabled = true
			if effort != "" {
				cat.Models[i].Efforts = sortEfforts(append(cat.Models[i].Efforts, effort))
			}
			cat.Models[i].SeenAt = nowStr
			replaced = true
			break
		}
	}
	if !replaced {
		var efforts []string
		if effort != "" {
			efforts = []string{effort}
		}
		cat.Models = append(cat.Models, RegisteredModel{
			ID:      baseID,
			Name:    baseName,
			Source:  ModelSourceCustom,
			Enabled: true,
			Efforts: efforts,
			SeenAt:  nowStr,
		})
	}
	repo.Accounts[key] = cat
	err := m.saveModelRepoLocked(repo)
	m.mu.Unlock()
	if err != nil {
		return ModelRepositorySnapshot{}, err
	}
	m.emitModels()
	return m.ListModels(), nil
}

// RemoveCustomModel removes a user-registered custom model from (harnessID, accountID) in <stateDir>/models.json.
func (m *HarnessManager) RemoveCustomModel(harnessID, accountID, modelID string) (ModelRepositorySnapshot, error) {
	spec, ok := findHarnessSpec(strings.TrimSpace(harnessID))
	if !ok {
		return ModelRepositorySnapshot{}, fmt.Errorf("%w: %q", ErrUnknownHarness, harnessID)
	}
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return ModelRepositorySnapshot{}, ErrEmptyModelID
	}

	m.mu.Lock()
	resolvedID, resolvedLabel := m.resolveAccountForModelsLocked(spec.id, accountID)
	repo := m.loadModelRepoLocked()
	key := accountCatalogKey(spec.id, resolvedID)
	cat := buildAccountCatalog(spec, resolvedID, resolvedLabel, repo.Accounts[key], repo.Accounts[key].HarnessID != "")
	cat.Models = slices.DeleteFunc(cat.Models, func(rm RegisteredModel) bool {
		return strings.EqualFold(rm.ID, modelID) && rm.Source == ModelSourceCustom
	})
	repo.Accounts[key] = cat
	err := m.saveModelRepoLocked(repo)
	m.mu.Unlock()
	if err != nil {
		return ModelRepositorySnapshot{}, err
	}
	m.emitModels()
	return m.ListModels(), nil
}
