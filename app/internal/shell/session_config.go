package shell

import (
	"context"
	"errors"
	"strings"

	"apex/app/internal/acp"
)

func (t *thread) applyUsageLocked(u *acp.UsageUpdate) {
	if u == nil {
		return
	}
	if u.Used >= 0 {
		t.contextUsed = u.Used
	}
	if u.Size > 0 {
		t.contextSize = u.Size
	}
	if u.Cost != nil {
		t.costAmount = u.Cost.Amount
		t.costCurrency = strings.TrimSpace(u.Cost.Currency)
	}
}

func (t *thread) syncFromConfigOptionsLocked() {
	for _, opt := range t.configOptions {
		cat := strings.ToLower(strings.TrimSpace(opt.Category))
		id := strings.ToLower(strings.TrimSpace(opt.ID))
		val := strings.TrimSpace(opt.CurrentValue)
		if val == "" {
			continue
		}
		switch {
		case cat == "model" || id == "model":
			t.model = val
		case cat == "thought_level" || id == "thought_level" || id == "effort":
			if norm := NormalizeEffort(val); norm != "" {
				t.effort = norm
			} else {
				t.effort = val
			}
		case cat == "mode" || id == "mode":
			t.mode = val
		case cat == "ultracode" || id == "ultracode":
			t.ultracode = strings.EqualFold(val, "on") || strings.EqualFold(val, "true") || val == "1"
		}
	}
}

func convertSessionModes(ms *acp.SessionModeState) []SessionMode {
	if ms == nil || len(ms.AvailableModes) == 0 {
		return nil
	}
	out := make([]SessionMode, 0, len(ms.AvailableModes))
	for _, m := range ms.AvailableModes {
		out = append(out, SessionMode{ID: m.ID, Name: m.Name, Description: m.Description})
	}
	return out
}

func convertConfigOptions(opts []acp.ConfigOption) []ConfigOption {
	if len(opts) == 0 {
		return nil
	}
	out := make([]ConfigOption, 0, len(opts))
	for _, o := range opts {
		vals := make([]ConfigOptionValue, 0, len(o.Options))
		for _, v := range o.Options {
			vals = append(vals, ConfigOptionValue{
				Value:       v.Value,
				Name:        v.Name,
				Description: v.Description,
				Group:       v.Group,
			})
		}
		out = append(out, ConfigOption{
			ID:           o.ID,
			Name:         o.Name,
			Description:  o.Description,
			Category:     o.Category,
			Type:         o.Type,
			CurrentValue: o.CurrentValue,
			Options:      vals,
		})
	}
	return out
}

func convertAvailableCommands(cmds []acp.AvailableCommand) []AvailableCommand {
	if len(cmds) == 0 {
		return nil
	}
	out := make([]AvailableCommand, 0, len(cmds))
	for _, c := range cmds {
		hint := ""
		if c.Input != nil {
			hint = strings.TrimSpace(c.Input.Hint)
		}
		out = append(out, AvailableCommand{
			Name:        strings.TrimSpace(c.Name),
			Description: strings.TrimSpace(c.Description),
			Hint:        hint,
		})
	}
	return out
}

func cloneSessionModes(in []SessionMode) []SessionMode {
	if len(in) == 0 {
		return nil
	}
	out := make([]SessionMode, len(in))
	copy(out, in)
	return out
}

func cloneConfigOptions(in []ConfigOption) []ConfigOption {
	if len(in) == 0 {
		return nil
	}
	out := make([]ConfigOption, len(in))
	for i, o := range in {
		if len(o.Options) > 0 {
			o.Options = append([]ConfigOptionValue(nil), o.Options...)
		}
		out[i] = o
	}
	return out
}

func cloneAvailableCommands(in []AvailableCommand) []AvailableCommand {
	if len(in) == 0 {
		return nil
	}
	out := make([]AvailableCommand, len(in))
	copy(out, in)
	return out
}

func findConfigOption(opts []acp.ConfigOption, categoriesOrIDs ...string) *acp.ConfigOption {
	for i := range opts {
		cat := strings.ToLower(strings.TrimSpace(opts[i].Category))
		id := strings.ToLower(strings.TrimSpace(opts[i].ID))
		for _, want := range categoriesOrIDs {
			if cat == want || id == want {
				return &opts[i]
			}
		}
	}
	return nil
}

func matchConfigOptionValue(opt *acp.ConfigOption, requested string) string {
	if opt == nil {
		return ""
	}
	req := strings.TrimSpace(requested)
	if req == "" {
		return ""
	}
	reqBase, _ := SplitModelAndEffort(req, "")
	for _, v := range opt.Options {
		if strings.EqualFold(v.Value, req) || strings.EqualFold(v.Name, req) {
			return v.Value
		}
	}
	if reqBase != "" {
		for _, v := range opt.Options {
			vBase, _ := SplitModelAndEffort(v.Value, "")
			if strings.EqualFold(vBase, reqBase) || strings.EqualFold(v.Value, reqBase) {
				return v.Value
			}
		}
	}
	return ""
}

func matchLegacyModelID(models *acp.SessionModelState, requestedModel, requestedEffort string) string {
	if models == nil || strings.TrimSpace(requestedModel) == "" {
		return ""
	}
	req := strings.TrimSpace(requestedModel)
	reqBase, reqEff := SplitModelAndEffort(req, requestedEffort)
	// Prefer exact match with effort suffix if available (e.g. gemini-4-neon-high).
	if reqEff != "" {
		for _, m := range models.AvailableModels {
			mBase, mEff := SplitModelAndEffort(m.ModelID, "")
			if strings.EqualFold(mBase, reqBase) && strings.EqualFold(mEff, reqEff) {
				return m.ModelID
			}
		}
	}
	for _, m := range models.AvailableModels {
		if strings.EqualFold(m.ModelID, req) || strings.EqualFold(m.Name, req) {
			return m.ModelID
		}
	}
	for _, m := range models.AvailableModels {
		mBase, _ := SplitModelAndEffort(m.ModelID, "")
		if strings.EqualFold(mBase, reqBase) {
			return m.ModelID
		}
	}
	return req
}

// applyInitialSessionConfig applies requestedModel and requestedEffort via ACP RPCs right after session/new or
// session/load so adapters that ignore spawn env vars (e.g. agy) still honor Launcher selections. Errors are
// non-fatal: if an adapter rejects a config option, the session continues with its default.
func applyInitialSessionConfig(
	ctx context.Context,
	client *acp.Client,
	sessionID string,
	sessModels *acp.SessionModelState,
	sessConfig []acp.ConfigOption,
	requestedModel string,
	requestedEffort string,
) (appliedModel, appliedEffort string, updatedConfig []acp.ConfigOption) {
	updatedConfig = sessConfig
	reqModel := strings.TrimSpace(requestedModel)
	reqEffort := NormalizeEffort(requestedEffort)

	// 1. Model selection: prefer configOptions ("model"), fall back to legacy session/set_model.
	if reqModel != "" {
		if opt := findConfigOption(updatedConfig, "model"); opt != nil {
			target := matchConfigOptionValue(opt, reqModel)
			if target == "" {
				target = reqModel
			}
			if !strings.EqualFold(opt.CurrentValue, target) {
				if next, err := client.SetConfigOption(ctx, sessionID, opt.ID, target); err == nil {
					if len(next) > 0 {
						updatedConfig = next
					}
					appliedModel = target
				}
			} else {
				appliedModel = opt.CurrentValue
			}
		} else {
			target := matchLegacyModelID(sessModels, reqModel, reqEffort)
			if target != "" && (sessModels == nil || !strings.EqualFold(sessModels.CurrentModelID, target)) {
				if err := client.SetModel(ctx, sessionID, target); err == nil {
					appliedModel = target
				}
			}
		}
	}

	// 2. Effort / thought_level selection via configOptions (re-read updatedConfig since model switch may change valid efforts).
	if reqEffort != "" {
		if opt := findConfigOption(updatedConfig, "thought_level", "effort"); opt != nil {
			target := matchConfigOptionValue(opt, reqEffort)
			if target == "" {
				target = reqEffort
			}
			if !strings.EqualFold(opt.CurrentValue, target) {
				if next, err := client.SetConfigOption(ctx, sessionID, opt.ID, target); err == nil {
					if len(next) > 0 {
						updatedConfig = next
					}
					appliedEffort = target
				}
			} else {
				appliedEffort = opt.CurrentValue
			}
		}
	}
	return appliedModel, appliedEffort, updatedConfig
}

// SetConfigOption updates one ACP config option on an active session and broadcasts the resulting state.
func (t *thread) SetConfigOption(ctx context.Context, configID, value string) error {
	configID = strings.TrimSpace(configID)
	value = strings.TrimSpace(value)
	if configID == "" || value == "" {
		return errors.New("configId and value are required")
	}
	t.mu.Lock()
	client, sid, gen := t.client, t.sessionID, t.gen
	state := t.state
	t.mu.Unlock()
	if client == nil || sid == "" || state == StateStopped || state == StateError {
		return ErrNoSession
	}
	next, err := client.SetConfigOption(ctx, sid, configID, value)
	if err != nil {
		return err
	}
	t.update(func() []SessionEvent {
		if t.gen != gen {
			return nil
		}
		if len(next) > 0 {
			t.configOptions = convertConfigOptions(next)
		} else {
			for i := range t.configOptions {
				if t.configOptions[i].ID == configID {
					t.configOptions[i].CurrentValue = value
				}
			}
		}
		t.syncFromConfigOptionsLocked()
		cat := strings.ToLower(configID)
		for _, o := range t.configOptions {
			if o.ID == configID && o.Category != "" {
				cat = strings.ToLower(o.Category)
				break
			}
		}
		if cat == "model" {
			t.requestedModel = t.model
		}
		return []SessionEvent{t.stateEventLocked()}
	})
	return nil
}

// SetMode switches the active session's mode via session/set_mode (falling back to a "mode" configOption if needed).
func (t *thread) SetMode(ctx context.Context, modeID string) error {
	modeID = strings.TrimSpace(modeID)
	if modeID == "" {
		return errors.New("modeId is required")
	}
	t.mu.Lock()
	client, sid, gen := t.client, t.sessionID, t.gen
	state := t.state
	var modeConfigID string
	for _, o := range t.configOptions {
		if strings.EqualFold(o.Category, "mode") || strings.EqualFold(o.ID, "mode") {
			modeConfigID = o.ID
			break
		}
	}
	t.mu.Unlock()
	if client == nil || sid == "" || state == StateStopped || state == StateError {
		return ErrNoSession
	}
	if err := client.SetMode(ctx, sid, modeID); err != nil {
		if modeConfigID != "" {
			return t.SetConfigOption(ctx, modeConfigID, modeID)
		}
		return err
	}
	t.update(func() []SessionEvent {
		if t.gen != gen {
			return nil
		}
		t.mode = modeID
		for i := range t.configOptions {
			if strings.EqualFold(t.configOptions[i].Category, "mode") || strings.EqualFold(t.configOptions[i].ID, "mode") {
				t.configOptions[i].CurrentValue = modeID
			}
		}
		return []SessionEvent{t.stateEventLocked()}
	})
	return nil
}

// SetModel switches the active session's model, preferring the ACP "model" configOption with session/set_model fallback.
func (t *thread) SetModel(ctx context.Context, modelID string) error {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return errors.New("modelId is required")
	}
	t.mu.Lock()
	client, sid, gen := t.client, t.sessionID, t.gen
	state := t.state
	var modelConfigID string
	for _, o := range t.configOptions {
		if strings.EqualFold(o.Category, "model") || strings.EqualFold(o.ID, "model") {
			modelConfigID = o.ID
			break
		}
	}
	t.mu.Unlock()
	if client == nil || sid == "" || state == StateStopped || state == StateError {
		return ErrNoSession
	}
	if modelConfigID != "" {
		return t.SetConfigOption(ctx, modelConfigID, modelID)
	}
	if err := client.SetModel(ctx, sid, modelID); err != nil {
		return err
	}
	t.update(func() []SessionEvent {
		if t.gen != gen {
			return nil
		}
		t.model = modelID
		t.requestedModel = modelID
		return []SessionEvent{t.stateEventLocked()}
	})
	return nil
}

// SetUltracode toggles Claude Ultracode mode on a thread. On a live Claude session with an "ultracode" configOption it
// calls session/set_config_option immediately; on stopped/error threads it updates the persisted flag for the next
// resume or restart.
func (t *thread) SetUltracode(ctx context.Context, enabled bool) error {
	t.mu.Lock()
	harness := strings.TrimSpace(t.harness)
	client, sid, gen := t.client, t.sessionID, t.gen
	state := t.state
	var optID string
	for _, o := range t.configOptions {
		if strings.EqualFold(strings.TrimSpace(o.Category), "ultracode") || strings.EqualFold(strings.TrimSpace(o.ID), "ultracode") {
			optID = o.ID
			break
		}
	}
	t.mu.Unlock()

	if harness != "" && !strings.EqualFold(harness, "claude") {
		return errors.New("ultracode is only supported on Claude Code sessions")
	}

	val := "off"
	if enabled {
		val = "on"
	}

	live := client != nil && sid != "" && state != StateStopped && state != StateError
	var nextOpts []acp.ConfigOption
	if live && optID != "" {
		var err error
		nextOpts, err = client.SetConfigOption(ctx, sid, optID, val)
		if err != nil {
			return err
		}
	}

	t.update(func() []SessionEvent {
		if live && t.gen != gen {
			return nil
		}
		t.ultracode = enabled
		if live && optID != "" {
			if len(nextOpts) > 0 {
				t.configOptions = convertConfigOptions(nextOpts)
			} else {
				for i := range t.configOptions {
					if t.configOptions[i].ID == optID {
						t.configOptions[i].CurrentValue = val
					}
				}
			}
			t.syncFromConfigOptionsLocked()
			return []SessionEvent{
				{Kind: EvSystem, Message: "ultracode: " + val},
				t.stateEventLocked(),
			}
		}
		return []SessionEvent{t.stateEventLocked()}
	})
	return nil
}
