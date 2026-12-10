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
	ErrEmptyModelID = errors.New("model id cannot be empty")
)

// ModelSource identifies where a registered model entry originated.
type ModelSource string

const (
	ModelSourceACP     ModelSource = "acp"     // live-reported by ACP session/new availableModels
	ModelSourceCurated ModelSource = "curated" // built-in fallback catalog before live probe
	ModelSourceCustom  ModelSource = "custom"  // user-registered custom model
)

// RegisteredModel is one model entry under a provider in the Model Repository.
type RegisteredModel struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Source ModelSource `json:"source"`
	Effort string      `json:"effort,omitempty"`
	SeenAt string      `json:"seenAt,omitempty"`
}

// ProviderModelCatalog holds one ACP provider's discovered, curated, and custom models plus probe/drift metadata.
type ProviderModelCatalog struct {
	HarnessID      string            `json:"harnessId"`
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
// Its schema is intentionally self-describing so `/apex-init` can consume it when standardizing apex binary state.
type ModelRepositorySnapshot struct {
	Version   int                    `json:"version"`
	Path      string                 `json:"path"`
	UpdatedAt string                 `json:"updatedAt,omitempty"`
	Providers []ProviderModelCatalog `json:"providers"`
}

type persistedModelRepo struct {
	Version   int                             `json:"version"`
	UpdatedAt string                          `json:"updatedAt,omitempty"`
	Providers map[string]ProviderModelCatalog `json:"providers"`
}

func curatedModelsForHarness(harnessID string) []RegisteredModel {
	switch harnessID {
	case "agy":
		return []RegisteredModel{
			{ID: "gemini-3.1-pro", Name: "Gemini 3.1 Pro", Source: ModelSourceCurated},
			{ID: "gemini-3.1-flash", Name: "Gemini 3.1 Flash", Source: ModelSourceCurated},
			{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6", Source: ModelSourceCurated},
			{ID: "claude-opus-4-6", Name: "Claude Opus 4.6", Source: ModelSourceCurated},
		}
	case "claude":
		return []RegisteredModel{
			{ID: "claude-opus-4-6", Name: "Claude Opus 4.6", Source: ModelSourceCurated},
			{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6", Source: ModelSourceCurated},
			{ID: "claude-haiku-4-5", Name: "Claude Haiku 4.5", Source: ModelSourceCurated},
		}
	case "codex":
		return []RegisteredModel{
			{ID: "gpt-5.4", Name: "GPT-5.4", Source: ModelSourceCurated},
			{ID: "gpt-5.3-codex", Name: "GPT-5.3 Codex", Source: ModelSourceCurated},
			{ID: "o3", Name: "o3", Source: ModelSourceCurated},
			{ID: "o4-mini", Name: "o4-mini", Source: ModelSourceCurated},
		}
	default:
		return nil
	}
}

func (m *HarnessManager) modelsRepoPath() string {
	if m.stateDir == "" {
		return ""
	}
	return filepath.Join(m.stateDir, "models.json")
}

func (m *HarnessManager) loadModelRepoLocked() persistedModelRepo {
	repo := persistedModelRepo{
		Version:   1,
		Providers: map[string]ProviderModelCatalog{},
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
	if parsed.Providers == nil {
		parsed.Providers = map[string]ProviderModelCatalog{}
	}
	if parsed.Version <= 0 {
		parsed.Version = 1
	}
	return parsed
}

func (m *HarnessManager) saveModelRepoLocked(repo persistedModelRepo) error {
	path := m.modelsRepoPath()
	if path == "" {
		return nil
	}
	repo.Version = 1
	repo.UpdatedAt = m.now().UTC().Format(time.RFC3339)
	return writeAtomicJSON(path, repo)
}

func buildProviderCatalog(spec harnessSpec, saved ProviderModelCatalog, hasSaved bool) ProviderModelCatalog {
	cat := ProviderModelCatalog{
		HarnessID: spec.id,
		Name:      spec.name,
		Badge:     spec.badge,
	}
	if hasSaved {
		cat.CurrentModelID = saved.CurrentModelID
		cat.LastProbedAt = saved.LastProbedAt
		cat.ProbeError = saved.ProbeError
		cat.DriftDetected = saved.DriftDetected
		cat.DriftSummary = saved.DriftSummary
		cat.Models = slices.Clone(saved.Models)
	}
	hasACP := slices.ContainsFunc(cat.Models, func(rm RegisteredModel) bool {
		return rm.Source == ModelSourceACP
	})
	if !hasACP {
		seen := make(map[string]bool, len(cat.Models))
		for _, rm := range cat.Models {
			seen[rm.ID] = true
		}
		var merged []RegisteredModel
		for _, cur := range curatedModelsForHarness(spec.id) {
			if !seen[cur.ID] {
				merged = append(merged, cur)
				seen[cur.ID] = true
			}
		}
		cat.Models = append(merged, cat.Models...)
	}
	return cat
}

// ListModels returns the current Model Repository snapshot across all managed providers.
func (m *HarnessManager) ListModels() ModelRepositorySnapshot {
	m.mu.Lock()
	repo := m.loadModelRepoLocked()
	path := m.modelsRepoPath()
	m.mu.Unlock()

	providers := make([]ProviderModelCatalog, 0, len(managedHarnessSpecs))
	for _, spec := range managedHarnessSpecs {
		saved, ok := repo.Providers[spec.id]
		providers = append(providers, buildProviderCatalog(spec, saved, ok))
	}
	return ModelRepositorySnapshot{
		Version:   1,
		Path:      path,
		UpdatedAt: repo.UpdatedAt,
		Providers: providers,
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

// probeProviderModels launches the ACP harness briefly (initialize + session/new) to read its reported availableModels.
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

	if _, err := client.Initialize(ctx, ClientInfo); err != nil {
		return nil, err
	}
	sess, err := client.NewSession(ctx, tmpDir)
	if err != nil {
		return nil, err
	}
	return sess.Models, nil
}

// DiscoverModels probes one provider (or all installed providers when harnessID == "") for live ACP-reported models,
// records drift relative to prior probes, persists <stateDir>/models.json, and emits EventModelsChanged.
func (m *HarnessManager) DiscoverModels(ctx context.Context, harnessID string) (ModelRepositorySnapshot, error) {
	harnessID = strings.TrimSpace(harnessID)
	var targets []harnessSpec
	if harnessID == "" {
		targets = managedHarnessSpecs
	} else {
		spec, ok := findHarnessSpec(harnessID)
		if !ok {
			return ModelRepositorySnapshot{}, fmt.Errorf("%w: %q", ErrUnknownHarness, harnessID)
		}
		targets = []harnessSpec{spec}
	}

	probeFn := m.probeModels
	if probeFn == nil {
		probeFn = defaultProbeProviderModels
	}

	for _, spec := range targets {
		cfg, err := m.ResolveLaunch(spec.id, "")
		if err != nil {
			if harnessID == "" {
				continue // skip uninstalled providers during Discover All
			}
			m.recordProbeError(spec, err)
			continue
		}
		probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		modelsState, probeErr := probeFn(probeCtx, cfg)
		cancel()
		if probeErr != nil {
			m.recordProbeError(spec, probeErr)
			continue
		}
		m.recordProbeSuccess(spec, modelsState)
	}

	m.emitModels()
	return m.ListModels(), nil
}

func (m *HarnessManager) recordProbeError(spec harnessSpec, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	repo := m.loadModelRepoLocked()
	cat := buildProviderCatalog(spec, repo.Providers[spec.id], repo.Providers[spec.id].HarnessID != "")
	cat.LastProbedAt = m.now().UTC().Format(time.RFC3339)
	cat.ProbeError = err.Error()
	repo.Providers[spec.id] = cat
	_ = m.saveModelRepoLocked(repo)
}

func (m *HarnessManager) recordProbeSuccess(spec harnessSpec, state *acp.SessionModelState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	repo := m.loadModelRepoLocked()
	prev, hasPrev := repo.Providers[spec.id]
	nowStr := m.now().UTC().Format(time.RFC3339)

	// Collect previous ACP-reported model IDs to detect drift.
	prevACP := map[string]bool{}
	var customModels []RegisteredModel
	if hasPrev {
		for _, rm := range prev.Models {
			switch rm.Source {
			case ModelSourceACP:
				prevACP[rm.ID] = true
			case ModelSourceCustom:
				customModels = append(customModels, rm)
			}
		}
	}

	var discovered []RegisteredModel
	newACP := map[string]bool{}
	currentID := ""
	if state != nil {
		currentID = strings.TrimSpace(state.CurrentModelID)
		for _, mi := range state.AvailableModels {
			rawID := strings.TrimSpace(mi.ModelID)
			if rawID == "" {
				continue
			}
			modelID, effort := SplitModelAndEffort(rawID, "")
			if modelID == "" {
				modelID = rawID
			}
			name := strings.TrimSpace(mi.Name)
			if name == "" {
				name = modelID
			}
			key := rawID
			if newACP[key] {
				continue
			}
			newACP[key] = true
			discovered = append(discovered, RegisteredModel{
				ID:     rawID,
				Name:   name,
				Source: ModelSourceACP,
				Effort: effort,
				SeenAt: nowStr,
			})
		}
		if currentID != "" && !newACP[currentID] {
			newACP[currentID] = true
			_, effort := SplitModelAndEffort(currentID, "")
			discovered = append(discovered, RegisteredModel{
				ID:     currentID,
				Name:   currentID,
				Source: ModelSourceACP,
				Effort: effort,
				SeenAt: nowStr,
			})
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

	var finalModels []RegisteredModel
	if len(discovered) > 0 {
		finalModels = append(finalModels, discovered...)
	} else {
		finalModels = append(finalModels, curatedModelsForHarness(spec.id)...)
	}
	for _, cm := range customModels {
		if !newACP[cm.ID] {
			finalModels = append(finalModels, cm)
		}
	}

	repo.Providers[spec.id] = ProviderModelCatalog{
		HarnessID:      spec.id,
		Name:           spec.name,
		Badge:          spec.badge,
		CurrentModelID: currentID,
		LastProbedAt:   nowStr,
		ProbeError:     "",
		DriftDetected:  driftDetected,
		DriftSummary:   driftSummary,
		Models:         finalModels,
	}
	_ = m.saveModelRepoLocked(repo)
}

// AddCustomModel registers a user-supplied model ID under harnessID in <stateDir>/models.json.
func (m *HarnessManager) AddCustomModel(harnessID, modelID, name string) (ModelRepositorySnapshot, error) {
	spec, ok := findHarnessSpec(strings.TrimSpace(harnessID))
	if !ok {
		return ModelRepositorySnapshot{}, fmt.Errorf("%w: %q", ErrUnknownHarness, harnessID)
	}
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return ModelRepositorySnapshot{}, ErrEmptyModelID
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = modelID
	}

	m.mu.Lock()
	repo := m.loadModelRepoLocked()
	cat := buildProviderCatalog(spec, repo.Providers[spec.id], repo.Providers[spec.id].HarnessID != "")
	nowStr := m.now().UTC().Format(time.RFC3339)
	replaced := false
	for i := range cat.Models {
		if cat.Models[i].ID == modelID {
			cat.Models[i].Name = name
			if cat.Models[i].Source != ModelSourceACP {
				cat.Models[i].Source = ModelSourceCustom
			}
			cat.Models[i].SeenAt = nowStr
			replaced = true
			break
		}
	}
	if !replaced {
		cat.Models = append(cat.Models, RegisteredModel{
			ID:     modelID,
			Name:   name,
			Source: ModelSourceCustom,
			SeenAt: nowStr,
		})
	}
	repo.Providers[spec.id] = cat
	err := m.saveModelRepoLocked(repo)
	m.mu.Unlock()
	if err != nil {
		return ModelRepositorySnapshot{}, err
	}
	m.emitModels()
	return m.ListModels(), nil
}

// RemoveCustomModel removes a user-registered custom model from harnessID in <stateDir>/models.json.
func (m *HarnessManager) RemoveCustomModel(harnessID, modelID string) (ModelRepositorySnapshot, error) {
	spec, ok := findHarnessSpec(strings.TrimSpace(harnessID))
	if !ok {
		return ModelRepositorySnapshot{}, fmt.Errorf("%w: %q", ErrUnknownHarness, harnessID)
	}
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return ModelRepositorySnapshot{}, ErrEmptyModelID
	}

	m.mu.Lock()
	repo := m.loadModelRepoLocked()
	cat := buildProviderCatalog(spec, repo.Providers[spec.id], repo.Providers[spec.id].HarnessID != "")
	cat.Models = slices.DeleteFunc(cat.Models, func(rm RegisteredModel) bool {
		return rm.ID == modelID && rm.Source == ModelSourceCustom
	})
	repo.Providers[spec.id] = cat
	err := m.saveModelRepoLocked(repo)
	m.mu.Unlock()
	if err != nil {
		return ModelRepositorySnapshot{}, err
	}
	m.emitModels()
	return m.ListModels(), nil
}
