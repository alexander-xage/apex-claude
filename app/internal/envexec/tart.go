package envexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"apex/app/internal/acp"
	"apex/internal/config"
)

// ParseTartList parses `tart list --format json` output, falling back to tabular `tart list` output.
func ParseTartList(output string) []TartVMInfo {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return []TartVMInfo{}
	}
	if strings.HasPrefix(trimmed, "[") {
		var raw []map[string]any
		if err := json.Unmarshal([]byte(trimmed), &raw); err == nil {
			out := make([]TartVMInfo, 0, len(raw))
			for _, item := range raw {
				info := TartVMInfo{
					Name:   pickString(item, "Name", "name"),
					Source: pickString(item, "Source", "source"),
					State:  pickString(item, "State", "state"),
					IP:     pickString(item, "IP", "ip"),
					DiskGB: pickInt(item, "Disk", "disk", "DiskGB", "diskGb"),
				}
				if info.Name != "" {
					out = append(out, info)
				}
			}
			return out
		}
	}

	// Tabular fallback: Source Name Disk Size State
	out := []TartVMInfo{}
	for _, line := range strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		if strings.EqualFold(fields[0], "Source") && strings.EqualFold(fields[1], "Name") {
			continue
		}
		info := TartVMInfo{
			Source: fields[0],
			Name:   fields[1],
			State:  fields[len(fields)-1],
		}
		if len(fields) >= 4 {
			if n, err := strconv.Atoi(strings.TrimSuffix(fields[2], "GB")); err == nil {
				info.DiskGB = n
			}
		}
		out = append(out, info)
	}
	return out
}

func pickString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func pickInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch n := v.(type) {
			case float64:
				return int(n)
			case int:
				return n
			case string:
				if parsed, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(n, "GB"))); err == nil {
					return parsed
				}
			}
		}
	}
	return 0
}

func (m *Manager) discoverTart(ctx context.Context) (bool, []TartVMInfo) {
	if m.hostOS != "darwin" {
		return false, []TartVMInfo{}
	}
	tartBin, err := m.runner.LookPath("tart")
	if err != nil {
		return false, []TartVMInfo{}
	}
	dctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	res, err := m.runner.Run(dctx, tartBin, []string{"list", "--format", "json"}, "", acp.SanitizedEnviron(), defaultExecMaxOutput)
	if err != nil && res.Stdout == "" {
		// Fallback to plain `tart list`.
		rctx, rcancel := context.WithTimeout(ctx, 8*time.Second)
		defer rcancel()
		res2, err2 := m.runner.Run(rctx, tartBin, []string{"list"}, "", acp.SanitizedEnviron(), defaultExecMaxOutput)
		if err2 != nil && res2.Stdout == "" {
			return true, []TartVMInfo{}
		}
		return true, ParseTartList(res2.Stdout)
	}
	return true, ParseTartList(res.Stdout)
}

func (m *Manager) tartIP(ctx context.Context, vmName string) (string, error) {
	if err := config.ValidateEnvIdentifier("vmName", vmName); err != nil {
		return "", fmt.Errorf("envexec: %w", err)
	}
	tartBin, err := m.runner.LookPath("tart")
	if err != nil {
		return "", fmt.Errorf("envexec: tart not found: %w", err)
	}
	ictx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	res, err := m.runner.Run(ictx, tartBin, []string{"ip", vmName, "--wait", "2"}, "", acp.SanitizedEnviron(), 4096)
	if err != nil {
		return "", err
	}
	ipStr := strings.TrimSpace(res.Stdout)
	if net.ParseIP(ipStr) == nil {
		return "", fmt.Errorf("envexec: tart returned invalid IP %q for VM %q", ipStr, vmName)
	}
	return ipStr, nil
}

func tartSummary(vmName string) string {
	if vmName == "" {
		return "Tart VM"
	}
	return "Tart (" + vmName + ")"
}

func (m *Manager) tartStatus(ctx context.Context, spec WorkspaceSpec, mounts []config.MountSpec) Status {
	cfg := spec.Config
	st := Status{
		WorkspaceID:     spec.WorkspaceID,
		RepoRoot:        spec.RepoRoot,
		Target:          config.EnvTart,
		State:           StateUnavailable,
		Summary:         tartSummary(cfg.VMName),
		HostOS:          m.hostOS,
		SupportedOnHost: m.hostOS == "darwin",
		GuestWorkDir:    cfg.WorkDir,
		VMName:          cfg.VMName,
		Host:            cfg.Host,
		User:            cfg.User,
		Port:            cfg.Port,
		CredentialID:    cfg.CredentialID,
		CredentialBound: cfg.CredentialID != "",
		HostKeyPolicy:   effectiveHostKeyPolicy(cfg.HostKeyPolicy),
		ForwardMCP:      cfg.ForwardMCP != nil && *cfg.ForwardMCP,
		Mounts:          mounts,
		CheckedAt:       nowRFC3339(),
	}
	m.applyStatusMetadata(spec, &st)
	if m.hostOS != "darwin" {
		st.Error = "Tart VMs require a macOS host"
		return st
	}
	if cfg.VMName == "" {
		st.State = StateError
		st.Error = "environment.vmName is required for tart target"
		return st
	}
	avail, vms := m.discoverTart(ctx)
	if !avail {
		st.Error = "tart binary not found on PATH"
		return st
	}
	var match *TartVMInfo
	for i := range vms {
		if vms[i].Name == cfg.VMName {
			match = &vms[i]
			break
		}
	}
	if match == nil {
		st.State = StateError
		st.Error = fmt.Sprintf("Tart VM %q not found", cfg.VMName)
		return st
	}
	if strings.EqualFold(match.State, "running") {
		st.State = StateRunning
		st.CanStop = true
		st.CanAttach = true
		if match.IP != "" && net.ParseIP(match.IP) != nil {
			st.GuestIP = match.IP
		} else if ip, err := m.tartIP(ctx, cfg.VMName); err == nil {
			st.GuestIP = ip
		}
		if st.GuestIP != "" && st.Host == "" {
			st.Host = st.GuestIP
		}
	} else {
		st.State = StateStopped
		st.CanStart = true
	}
	return st
}

func (m *Manager) tartStart(ctx context.Context, spec WorkspaceSpec, mounts []config.MountSpec) (Status, error) {
	if m.hostOS != "darwin" {
		return m.tartStatus(ctx, spec, mounts), errors.New("envexec: Tart VMs require a macOS host")
	}
	cfg := spec.Config
	if cfg.VMName == "" {
		return m.tartStatus(ctx, spec, mounts), errors.New("envexec: vmName is required for tart start")
	}
	if err := config.ValidateEnvIdentifier("vmName", cfg.VMName); err != nil {
		return m.tartStatus(ctx, spec, mounts), fmt.Errorf("envexec: %w", err)
	}
	tartBin, err := m.runner.LookPath("tart")
	if err != nil {
		return m.tartStatus(ctx, spec, mounts), fmt.Errorf("envexec: tart not found: %w", err)
	}

	args := []string{"run"}
	if cfg.Headless == nil || *cfg.Headless {
		args = append(args, "--no-graphics")
	}
	// Only mount explicitly validated, non-sensitive directories.
	for _, mt := range mounts {
		if config.IsSensitiveHostPath(mt.HostPath) {
			return m.tartStatus(ctx, spec, mounts), fmt.Errorf("envexec: refusing to mount sensitive host path %q", mt.HostPath)
		}
		tag := mt.Tag
		if tag == "" {
			tag = "share"
		}
		if strings.ContainsAny(tag, ":,") || strings.ContainsAny(mt.HostPath, ":,") {
			return m.tartStatus(ctx, spec, mounts), fmt.Errorf("envexec: tart mount contains forbidden delimiter ':' or ','")
		}
		dirArg := fmt.Sprintf("%s:%s", tag, mt.HostPath)
		if mt.ReadOnly {
			dirArg += ":ro"
		}
		args = append(args, "--dir="+dirArg)
	}
	args = append(args, cfg.VMName)

	key := workspaceKey(spec)
	// Stop any stale tracked background handle before launching a new one.
	if old := m.takeBackgroundProc(key); old != nil {
		_ = old.Stop()
	}

	proc, err := m.runner.StartBackground(tartBin, args, acp.SanitizedEnviron())
	if err != nil {
		st := m.tartStatus(ctx, spec, mounts)
		st.State = StateError
		st.Error = err.Error()
		return st, fmt.Errorf("envexec: start tart VM %q: %w", cfg.VMName, err)
	}
	m.setBackgroundProc(key, proc)

	st := m.tartStatus(ctx, spec, mounts)
	if st.State == StateStopped {
		st.State = StateStarting
		st.CanStart = false
		st.CanStop = true
	}
	return st, nil
}

func (m *Manager) tartStop(ctx context.Context, spec WorkspaceSpec, mounts []config.MountSpec) (Status, error) {
	if m.hostOS != "darwin" {
		return m.tartStatus(ctx, spec, mounts), errors.New("envexec: Tart VMs require a macOS host")
	}
	cfg := spec.Config
	if cfg.VMName == "" {
		return m.tartStatus(ctx, spec, mounts), errors.New("envexec: vmName is required for tart stop")
	}
	if err := config.ValidateEnvIdentifier("vmName", cfg.VMName); err != nil {
		return m.tartStatus(ctx, spec, mounts), fmt.Errorf("envexec: %w", err)
	}
	tartBin, err := m.runner.LookPath("tart")
	if err != nil {
		return m.tartStatus(ctx, spec, mounts), fmt.Errorf("envexec: tart not found: %w", err)
	}
	sctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, stopErr := m.runner.Run(sctx, tartBin, []string{"stop", cfg.VMName}, "", acp.SanitizedEnviron(), 8192)
	if proc := m.takeBackgroundProc(workspaceKey(spec)); proc != nil {
		_ = proc.Stop()
	}
	if stopErr != nil {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = stopErr.Error()
		}
		st := m.tartStatus(ctx, spec, mounts)
		st.State = StateError
		st.Error = msg
		return st, fmt.Errorf("envexec: stop tart VM %q: %s", cfg.VMName, msg)
	}
	return m.tartStatus(ctx, spec, mounts), nil
}

func (m *Manager) resolveTartSSHHost(ctx context.Context, spec WorkspaceSpec) (string, error) {
	if spec.Config.Host != "" {
		return spec.Config.Host, nil
	}
	if spec.Config.VMName == "" {
		return "", errors.New("envexec: tart VM has neither host nor vmName configured")
	}
	ip, err := m.tartIP(ctx, spec.Config.VMName)
	if err != nil {
		return "", fmt.Errorf("envexec: resolve IP for tart VM %q: %w", spec.Config.VMName, err)
	}
	return ip, nil
}
