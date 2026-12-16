package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/version"
)

// DoctorCheck represents one diagnostic check in `berth doctor --json`.
type DoctorCheck struct {
	ID        string `json:"id"`
	Status    string `json:"status"` // "ok" | "warn" | "error"
	Installed *bool  `json:"installed,omitempty"`
	Path      string `json:"path,omitempty"`
	Summary   string `json:"summary"`
}

// DoctorReport matches the shared JSON contract for `berth doctor --json`.
type DoctorReport struct {
	OK        bool          `json:"ok"`
	Version   string        `json:"version"`
	OS        string        `json:"os"`
	Arch      string        `json:"arch"`
	BerthHome string        `json:"berthHome"`
	Checks    []DoctorCheck `json:"checks"`
}

// RunDoctor executes OS metric, daemon, agent hook, and skill diagnostics.
func RunDoctor(cfg config.Config, opts Options) DoctorReport {
	checks := []DoctorCheck{
		checkMetrics(),
		checkDaemon(cfg.HomeDir),
		checkAgentHook(AgentClaude, opts),
		checkAgentHook(AgentCodex, opts),
		checkAgentHook(AgentAgy, opts),
		checkSkills(opts),
	}

	ok := true
	for _, c := range checks {
		if c.Status == "error" {
			ok = false
			break
		}
	}

	return DoctorReport{
		OK:        ok,
		Version:   version.Current(),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		BerthHome: cfg.HomeDir,
		Checks:    checks,
	}
}

func checkMetrics() DoctorCheck {
	fpMethod, fpErr := platform.FootprintDiagnostics()
	mem, memErr := platform.ReadMemoryMetrics()

	if errors.Is(fpErr, platform.ErrUnsupportedOS) || errors.Is(memErr, platform.ErrUnsupportedOS) {
		return DoctorCheck{
			ID:      "metrics",
			Status:  "error",
			Summary: fmt.Sprintf("unsupported platform %s/%s", runtime.GOOS, runtime.GOARCH),
		}
	}
	if memErr != nil {
		return DoctorCheck{
			ID:      "metrics",
			Status:  "error",
			Summary: fmt.Sprintf("failed to read system memory metrics: %v", memErr),
		}
	}

	cpuSummary := "cpu=unavailable"
	if mem.CPUSupported {
		src := mem.CPUSource
		if src == "" {
			src = "unknown"
		}
		cpuSummary = fmt.Sprintf("cpu=%s (%d%%)", src, mem.CPUPct)
	}

	summary := fmt.Sprintf("footprint=%s, free=%s (%d%%), pressure=%s (%s), %s",
		fpMethod, mem.FreeSource, mem.FreePct, mem.PressureSource, mem.Pressure, cpuSummary)

	if fpErr != nil || fpMethod == "ps_rss_fallback" {
		if fpErr != nil {
			summary = fmt.Sprintf("footprint fallback (%s: %v), free=%s (%d%%), pressure=%s (%s), %s",
				fpMethod, fpErr, mem.FreeSource, mem.FreePct, mem.PressureSource, mem.Pressure, cpuSummary)
		}
		return DoctorCheck{
			ID:      "metrics",
			Status:  "warn",
			Summary: summary,
		}
	}
	if mem.FreeSource == "vm_stat" || mem.FreeSource == "sysctl" {
		return DoctorCheck{
			ID:      "metrics",
			Status:  "warn",
			Summary: summary + " (memory_pressure unavailable; using fallback)",
		}
	}
	return DoctorCheck{
		ID:      "metrics",
		Status:  "ok",
		Summary: summary,
	}
}

func checkDaemon(homeDir string) DoctorCheck {
	client, err := daemon.Dial(homeDir)
	if err == nil {
		defer client.Close()
		st, stErr := client.Status()
		if stErr == nil && st != nil {
			return DoctorCheck{
				ID:      "daemon",
				Status:  "ok",
				Summary: fmt.Sprintf("running (version %s, pid %d, %d running, %d leases)", st.DaemonVersion, st.DaemonPID, len(st.Running), len(st.Leases)),
			}
		}
		return DoctorCheck{
			ID:      "daemon",
			Status:  "warn",
			Summary: fmt.Sprintf("socket reachable but status failed: %v", stErr),
		}
	}

	// Daemon is on-demand; verify BERTH_HOME is creatable/writable.
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		return DoctorCheck{
			ID:      "daemon",
			Status:  "error",
			Summary: fmt.Sprintf("BERTH_HOME %s is not writable: %v", homeDir, err),
		}
	}
	tmp, err := os.CreateTemp(homeDir, ".doctor-probe-*")
	if err != nil {
		return DoctorCheck{
			ID:      "daemon",
			Status:  "error",
			Summary: fmt.Sprintf("BERTH_HOME %s is not writable: %v", homeDir, err),
		}
	}
	name := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(name)

	return DoctorCheck{
		ID:      "daemon",
		Status:  "ok",
		Summary: "idle (starts automatically on demand)",
	}
}

func checkAgentHook(agent string, opts Options) DoctorCheck {
	id := "hook." + agent
	cfgPath, _, err := ResolveAgentPaths(agent, opts)
	if err != nil {
		f := false
		return DoctorCheck{
			ID:        id,
			Status:    "error",
			Installed: &f,
			Summary:   err.Error(),
		}
	}

	installed, binPath, parseErr := InspectAgentHook(agent, cfgPath)
	if parseErr != nil {
		f := false
		return DoctorCheck{
			ID:        id,
			Status:    "error",
			Installed: &f,
			Path:      cfgPath,
			Summary:   fmt.Sprintf("invalid JSON in %s: %v", cfgPath, parseErr),
		}
	}
	if !installed {
		f := false
		if !IsAgentPresent(agent, opts) {
			return DoctorCheck{
				ID:        id,
				Status:    "ok",
				Installed: &f,
				Path:      cfgPath,
				Summary:   "not installed on this machine (skipped)",
			}
		}
		return DoctorCheck{
			ID:        id,
			Status:    "warn",
			Installed: &f,
			Path:      cfgPath,
			Summary:   "not installed (run `berth setup`)",
		}
	}

	t := true
	if !binaryReachable(binPath) {
		return DoctorCheck{
			ID:        id,
			Status:    "warn",
			Installed: &t,
			Path:      cfgPath,
			Summary:   fmt.Sprintf("installed, but binary %q was not found (re-run `berth setup`)", binPath),
		}
	}
	summary := fmt.Sprintf("installed (%s)", binPath)
	if agent == AgentCodex {
		summary += " — " + codexTrustNote
	}
	return DoctorCheck{
		ID:        id,
		Status:    "ok",
		Installed: &t,
		Path:      cfgPath,
		Summary:   summary,
	}
}

// InspectAgentHook reports whether a berth hook is installed in cfgPath and returns its binary path.
func InspectAgentHook(agent, cfgPath string) (installed bool, binPath string, err error) {
	raw, readErr := os.ReadFile(cfgPath)
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			return false, "", nil
		}
		return false, "", readErr
	}
	obj, parseErr := ParseOrderedObject(raw)
	if parseErr != nil {
		return false, "", parseErr
	}

	switch agent {
	case AgentClaude, AgentCodex:
		rawHooks, ok := obj.Get("hooks")
		if !ok {
			return false, "", nil
		}
		hooksObj, err := ParseOrderedObject(rawHooks)
		if err != nil {
			return false, "", err
		}
		rawPre, ok := hooksObj.Get("PreToolUse")
		if !ok {
			return false, "", nil
		}
		var groups []matcherGroup
		if err := json.Unmarshal(rawPre, &groups); err != nil {
			return false, "", err
		}
		for _, g := range groups {
			for _, h := range g.Hooks {
				if bp, matched := extractBerthHookCommand(h.Command, agent); matched {
					return true, bp, nil
				}
			}
		}
		return false, "", nil

	case AgentAgy:
		rawBerth, ok := obj.Get("berth")
		if !ok {
			return false, "", nil
		}
		var entry struct {
			PreToolUse []matcherGroup `json:"PreToolUse"`
		}
		if err := json.Unmarshal(rawBerth, &entry); err != nil {
			return false, "", err
		}
		for _, g := range entry.PreToolUse {
			for _, h := range g.Hooks {
				if bp, matched := extractBerthHookCommand(h.Command, agent); matched {
					return true, bp, nil
				}
			}
		}
		return false, "", nil
	}
	return false, "", nil
}

func checkSkills(opts Options) DoctorCheck {
	installedAgents := []string{}
	missingAgents := []string{}
	skippedAgents := []string{}
	for _, agent := range AllAgents {
		_, skillPath, err := ResolveAgentPaths(agent, opts)
		if err != nil {
			missingAgents = append(missingAgents, agent)
			continue
		}
		if fileExists(skillPath) {
			installedAgents = append(installedAgents, agent)
		} else if IsAgentPresent(agent, opts) {
			missingAgents = append(missingAgents, agent)
		} else {
			skippedAgents = append(skippedAgents, agent)
		}
	}

	if len(installedAgents) == 0 && len(missingAgents) == 0 {
		f := false
		return DoctorCheck{
			ID:        "skills",
			Status:    "ok",
			Installed: &f,
			Summary:   "no supported agents detected on this machine (skipped)",
		}
	}
	if len(missingAgents) == 0 {
		t := true
		summary := fmt.Sprintf("installed for all %d agents (%s)", len(installedAgents), strings.Join(installedAgents, ", "))
		if len(skippedAgents) > 0 {
			summary = fmt.Sprintf("installed for detected agents (%s); skipped absent: %s",
				strings.Join(installedAgents, ", "), strings.Join(skippedAgents, ", "))
		}
		return DoctorCheck{
			ID:        "skills",
			Status:    "ok",
			Installed: &t,
			Summary:   summary,
		}
	}
	f := len(installedAgents) > 0
	presentTotal := len(installedAgents) + len(missingAgents)
	return DoctorCheck{
		ID:        "skills",
		Status:    "warn",
		Installed: &f,
		Summary:   fmt.Sprintf("%d/%d installed (missing: %s; run `berth setup`)", len(installedAgents), presentTotal, strings.Join(missingAgents, ", ")),
	}
}

func binaryReachable(binPath string) bool {
	if binPath == "" {
		return false
	}
	if filepath.IsAbs(binPath) {
		fi, err := os.Stat(binPath)
		return err == nil && !fi.IsDir()
	}
	_, err := exec.LookPath(binPath)
	return err == nil
}
