package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xrchitron/berth/internal/config"
)

// Scenario S15: setup installs hooks & skills across Claude, Codex, and Antigravity without
// disturbing existing hooks or key order, and --remove cleanly restores the original configs.
func TestSetupInstallAndRemovePreservesExistingHooksAndKeyOrder(t *testing.T) {
	tmp := t.TempDir()
	claudeDir := filepath.Join(tmp, "claude")
	codexDir := filepath.Join(tmp, "codex")
	agyDir := filepath.Join(tmp, "agy")
	for _, d := range []string{claudeDir, codexDir, agyDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Fake berth binary on disk so doctor verifies binary reachability too.
	fakeBin := filepath.Join(tmp, "berth")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Seed pre-existing configs with non-alphabetical keys and other tools' hooks.
	claudeInitial := `{
  "zebraKey": "keep-first",
  "hooks": {
    "SessionStart": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "./other-session-start.sh"
          }
        ]
      }
    ],
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "./other-guard.sh"
          }
        ]
      }
    ]
  },
  "alphaKey": 42
}
`
	codexInitial := `{
  "zMeta": true,
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Write",
        "hooks": [
          {
            "type": "command",
            "command": "./codex-write-guard.sh"
          }
        ]
      }
    ]
  },
  "aMeta": "preserve-last"
}
`
	agyInitial := `{
  "safety-gate": {
    "PreToolUse": [
      {
        "matcher": "run_command",
        "hooks": [
          {
            "type": "command",
            "command": "./safety.sh"
          }
        ]
      }
    ]
  },
  "alpha-lint": {
    "PostToolUse": [
      {
        "matcher": "write_file",
        "hooks": [
          {
            "type": "command",
            "command": "./lint.sh"
          }
        ]
      }
    ]
  }
}
`

	claudeCfg := filepath.Join(claudeDir, "settings.json")
	codexCfg := filepath.Join(codexDir, "hooks.json")
	agyCfg := filepath.Join(agyDir, "hooks.json")
	if err := os.WriteFile(claudeCfg, []byte(claudeInitial), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexCfg, []byte(codexInitial), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agyCfg, []byte(agyInitial), 0o644); err != nil {
		t.Fatal(err)
	}

	opts := Options{
		Agents:       AllAgents,
		BinaryPath:   fakeBin,
		ClaudeDir:    claudeDir,
		CodexDir:     codexDir,
		AgyConfigDir: agyDir,
	}

	// Install once.
	res, err := Run(opts)
	if err != nil {
		t.Fatalf("Run(install) error: %v", err)
	}
	if !res.OK || res.Action != "install" || res.DryRun || res.BinaryPath != fakeBin || len(res.Agents) != 3 {
		t.Fatalf("unexpected setup install result: %+v", res)
	}
	for _, a := range res.Agents {
		if !a.HookInstalled || !a.SkillInstalled {
			t.Fatalf("expected hook+skill installed for %s: %+v", a.Agent, a)
		}
		if a.Agent == AgentCodex && a.Note != codexTrustNote {
			t.Fatalf("expected codex trust note, got %q", a.Note)
		}
	}

	// Install a second time to verify idempotency (no duplicate entries).
	if _, err := Run(opts); err != nil {
		t.Fatalf("second Run(install) error: %v", err)
	}

	// Verify key order & non-berth hooks preserved after install.
	assertTopKeyOrder(t, claudeCfg, []string{"zebraKey", "hooks", "alphaKey"})
	assertTopKeyOrder(t, codexCfg, []string{"zMeta", "hooks", "aMeta"})
	assertTopKeyOrder(t, agyCfg, []string{"safety-gate", "alpha-lint", "berth"})

	claudeBytes, _ := os.ReadFile(claudeCfg)
	if count := strings.Count(string(claudeBytes), "hook claude"); count != 1 {
		t.Fatalf("expected exactly 1 claude berth hook after idempotent install, found %d:\n%s", count, string(claudeBytes))
	}
	if !strings.Contains(string(claudeBytes), "./other-guard.sh") || !strings.Contains(string(claudeBytes), "./other-session-start.sh") {
		t.Fatalf("existing claude hooks were clobbered:\n%s", string(claudeBytes))
	}

	// Verify doctor reports all hooks and skills installed.
	cfg := config.Config{HomeDir: filepath.Join(tmp, "berth-home")}
	doc := RunDoctor(cfg, opts)
	if !doc.OK {
		t.Fatalf("expected doctor OK=true, got %+v", doc)
	}
	checkMap := make(map[string]DoctorCheck)
	for _, c := range doc.Checks {
		checkMap[c.ID] = c
	}
	for _, id := range []string{"metrics", "daemon", "hook.claude", "hook.codex", "hook.agy", "skills"} {
		c, ok := checkMap[id]
		if !ok {
			t.Fatalf("missing doctor check %q", id)
		}
		if id != "metrics" && c.Status != "ok" {
			t.Fatalf("doctor check %s status=%s summary=%q, want ok", id, c.Status, c.Summary)
		}
		if strings.HasPrefix(id, "hook.") || id == "skills" {
			if c.Installed == nil || !*c.Installed {
				t.Fatalf("doctor check %s installed=%v, want true", id, c.Installed)
			}
		}
	}

	// Remove everything.
	rmOpts := opts
	rmOpts.Remove = true
	rmRes, err := Run(rmOpts)
	if err != nil {
		t.Fatalf("Run(remove) error: %v", err)
	}
	if !rmRes.OK || rmRes.Action != "remove" {
		t.Fatalf("unexpected remove result: %+v", rmRes)
	}
	for _, a := range rmRes.Agents {
		if a.HookInstalled || a.SkillInstalled {
			t.Fatalf("expected hook+skill removed for %s: %+v", a.Agent, a)
		}
	}

	// Verify original configs are restored cleanly with exact key order and sibling hooks intact.
	assertTopKeyOrder(t, claudeCfg, []string{"zebraKey", "hooks", "alphaKey"})
	assertTopKeyOrder(t, codexCfg, []string{"zMeta", "hooks", "aMeta"})
	assertTopKeyOrder(t, agyCfg, []string{"safety-gate", "alpha-lint"})

	for _, p := range []string{claudeCfg, codexCfg, agyCfg} {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if strings.Contains(string(raw), "berth") {
			t.Fatalf("expected zero berth references in %s after --remove, got:\n%s", p, string(raw))
		}
	}

	// Verify original non-berth hooks still exist verbatim.
	cAfter, _ := os.ReadFile(claudeCfg)
	if !strings.Contains(string(cAfter), "./other-guard.sh") || !strings.Contains(string(cAfter), "./other-session-start.sh") {
		t.Fatalf("claude sibling hooks missing after remove:\n%s", string(cAfter))
	}
	xAfter, _ := os.ReadFile(codexCfg)
	if !strings.Contains(string(xAfter), "./codex-write-guard.sh") {
		t.Fatalf("codex sibling hook missing after remove:\n%s", string(xAfter))
	}
	aAfter, _ := os.ReadFile(agyCfg)
	if !strings.Contains(string(aAfter), "./safety.sh") || !strings.Contains(string(aAfter), "./lint.sh") {
		t.Fatalf("agy sibling hooks missing after remove:\n%s", string(aAfter))
	}

	// Verify skill files and skills/berth dirs are removed.
	for _, agent := range AllAgents {
		_, sp, _ := ResolveAgentPaths(agent, opts)
		if _, err := os.Stat(sp); !os.IsNotExist(err) {
			t.Fatalf("expected skill %s removed, stat err=%v", sp, err)
		}
	}
}

func TestSetupDryRunAndNoSkillsLeaveDiskUntouched(t *testing.T) {
	tmp := t.TempDir()
	opts := Options{
		Agents:       []string{AgentClaude, AgentAgy},
		DryRun:       true,
		NoSkills:     true,
		BinaryPath:   "/usr/local/bin/berth",
		ClaudeDir:    filepath.Join(tmp, "claude"),
		AgyConfigDir: filepath.Join(tmp, "agy"),
	}

	res, err := Run(opts)
	if err != nil {
		t.Fatalf("Run(dry-run) error: %v", err)
	}
	if !res.OK || !res.DryRun || len(res.Agents) != 2 {
		t.Fatalf("unexpected dry-run result: %+v", res)
	}
	for _, a := range res.Agents {
		if _, err := os.Stat(a.ConfigPath); !os.IsNotExist(err) {
			t.Fatalf("dry-run must not write %s", a.ConfigPath)
		}
		if a.SkillInstalled {
			t.Fatalf("expected skillInstalled=false with --no-skills")
		}
	}
}

func TestSetupJSONSchemaMatchesSharedContract(t *testing.T) {
	tmp := t.TempDir()
	opts := Options{
		Agents:       AllAgents,
		BinaryPath:   "/tmp/berth",
		ClaudeDir:    filepath.Join(tmp, "claude"),
		CodexDir:     filepath.Join(tmp, "codex"),
		AgyConfigDir: filepath.Join(tmp, "agy"),
	}
	res, err := Run(opts)
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, k := range []string{"ok", "action", "dryRun", "binaryPath", "agents"} {
		if _, ok := raw[k]; !ok {
			t.Fatalf("missing key %q in setup JSON: %s", k, string(b))
		}
	}
	agents := raw["agents"].([]any)
	for _, item := range agents {
		m := item.(map[string]any)
		for _, k := range []string{"agent", "hookInstalled", "skillInstalled", "configPath", "note"} {
			if _, ok := m[k]; !ok {
				t.Fatalf("missing key %q in setup agent entry: %s", k, string(b))
			}
		}
	}
}

func TestSetupAutoDetectsInstalledAgentsAndDoctorStaysGreenForSingleAgent(t *testing.T) {
	tmp := t.TempDir()
	claudeDir := filepath.Join(tmp, "claude")
	codexDir := filepath.Join(tmp, "codex")
	agyDir := filepath.Join(tmp, "agy")
	// Only Claude exists on this machine (via config directory).
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}

	fakeBin := filepath.Join(tmp, "berth")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	opts := Options{
		BinaryPath:   fakeBin,
		ClaudeDir:    claudeDir,
		CodexDir:     codexDir,
		AgyConfigDir: agyDir,
		LookPath:     func(string) bool { return false },
	}

	res, err := Run(opts)
	if err != nil {
		t.Fatalf("Run(auto-detect) error: %v", err)
	}
	if !res.OK || len(res.Agents) != 3 {
		t.Fatalf("unexpected auto-detect result: %+v", res)
	}

	byAgent := make(map[string]AgentResult)
	for _, a := range res.Agents {
		byAgent[a.Agent] = a
	}

	if !byAgent[AgentClaude].HookInstalled || !byAgent[AgentClaude].SkillInstalled || byAgent[AgentClaude].Skipped {
		t.Fatalf("expected claude installed, got %+v", byAgent[AgentClaude])
	}
	for _, absent := range []string{AgentCodex, AgentAgy} {
		ar := byAgent[absent]
		if ar.HookInstalled || ar.SkillInstalled || !ar.Skipped || ar.Note != agentAbsentNote {
			t.Fatalf("expected %s skipped with absent note, got %+v", absent, ar)
		}
	}
	// Must not create missing directories for absent agents.
	if _, err := os.Stat(codexDir); !os.IsNotExist(err) {
		t.Fatalf("codex dir should not be created when absent, stat err=%v", err)
	}
	if _, err := os.Stat(agyDir); !os.IsNotExist(err) {
		t.Fatalf("agy dir should not be created when absent, stat err=%v", err)
	}

	// Doctor on this Claude-only machine must be all-green (status=ok for absent agents & skills).
	cfg := config.Config{HomeDir: filepath.Join(tmp, "berth-home")}
	doc := RunDoctor(cfg, opts)
	if !doc.OK {
		t.Fatalf("expected doctor OK=true, got %+v", doc)
	}
	checkMap := make(map[string]DoctorCheck)
	for _, c := range doc.Checks {
		checkMap[c.ID] = c
	}
	for _, absentID := range []string{"hook.codex", "hook.agy"} {
		c := checkMap[absentID]
		if c.Status != "ok" {
			t.Fatalf("%s status = %q, want ok (summary=%q)", absentID, c.Status, c.Summary)
		}
		if c.Installed == nil || *c.Installed {
			t.Fatalf("%s installed = %v, want false", absentID, c.Installed)
		}
		if !strings.Contains(c.Summary, "not installed on this machine (skipped)") {
			t.Fatalf("%s summary = %q, want skipped summary", absentID, c.Summary)
		}
	}
	if skillsCheck := checkMap["skills"]; skillsCheck.Status != "ok" {
		t.Fatalf("skills status = %q, want ok on Claude-only host (summary=%q)", skillsCheck.Status, skillsCheck.Summary)
	}

	// Remove with no --agents checks all 3 and never creates missing folders.
	rmOpts := opts
	rmOpts.Remove = true
	if _, err := Run(rmOpts); err != nil {
		t.Fatalf("Run(remove) error: %v", err)
	}
	if _, err := os.Stat(codexDir); !os.IsNotExist(err) {
		t.Fatalf("remove must not create absent codex dir")
	}
	if _, err := os.Stat(agyDir); !os.IsNotExist(err) {
		t.Fatalf("remove must not create absent agy dir")
	}
}

func TestSetupAutoDetectsViaBinaryLookupAndReportsGuidanceWhenZeroAgentsFound(t *testing.T) {
	t.Run("binary lookup detects agy even when config dir does not exist yet", func(t *testing.T) {
		tmp := t.TempDir()
		opts := Options{
			BinaryPath:   "/usr/local/bin/berth",
			ClaudeDir:    filepath.Join(tmp, "claude"),
			CodexDir:     filepath.Join(tmp, "codex"),
			AgyConfigDir: filepath.Join(tmp, "agy"),
			LookPath:     func(bin string) bool { return bin == "agy" },
		}
		res, err := Run(opts)
		if err != nil {
			t.Fatalf("Run error: %v", err)
		}
		for _, a := range res.Agents {
			if a.Agent == AgentAgy {
				if !a.HookInstalled || a.Skipped {
					t.Fatalf("expected agy installed via CLI binary detection, got %+v", a)
				}
			} else if !a.Skipped {
				t.Fatalf("expected %s skipped, got %+v", a.Agent, a)
			}
		}
	})

	t.Run("zero agents detected reports explicit --agents guidance without creating dirs", func(t *testing.T) {
		tmp := t.TempDir()
		opts := Options{
			BinaryPath:   "/usr/local/bin/berth",
			ClaudeDir:    filepath.Join(tmp, "claude"),
			CodexDir:     filepath.Join(tmp, "codex"),
			AgyConfigDir: filepath.Join(tmp, "agy"),
			LookPath:     func(string) bool { return false },
		}
		res, err := Run(opts)
		if err != nil {
			t.Fatalf("Run error: %v", err)
		}
		if !res.OK {
			t.Fatalf("expected OK=true when zero agents detected")
		}
		if !strings.Contains(res.Summary, "--agents claude,codex,agy") {
			t.Fatalf("Summary = %q, want guidance suggesting --agents claude,codex,agy", res.Summary)
		}
		for _, a := range res.Agents {
			if !a.Skipped || a.HookInstalled || a.SkillInstalled {
				t.Fatalf("expected %s skipped, got %+v", a.Agent, a)
			}
		}
	})
}

func assertTopKeyOrder(t *testing.T, path string, want []string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	obj, err := ParseOrderedObject(raw)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	got := obj.Keys()
	if len(got) != len(want) {
		t.Fatalf("%s top-level keys = %v, want %v", path, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s top-level key[%d] = %q, want %q (all=%v)", path, i, got[i], want[i], got)
		}
	}
}
