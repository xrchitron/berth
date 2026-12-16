package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/xrchitron/berth/skills"
)

const (
	AgentClaude = "claude"
	AgentCodex  = "codex"
	AgentAgy    = "agy"

	codexTrustNote      = "Run /hooks in Codex once to trust the hook"
	agentAbsentNote     = "not installed on this machine"
	noAgentsSummaryNote = "No supported agents detected on this machine; pass --agents claude,codex,agy to install explicitly."
)

// AllAgents defines the canonical ordering of supported coding agents.
var AllAgents = []string{AgentClaude, AgentCodex, AgentAgy}

// Options controls `berth setup` execution.
type Options struct {
	Agents       []string
	Remove       bool
	DryRun       bool
	NoSkills     bool
	BinaryPath   string
	ClaudeDir    string
	CodexDir     string
	AgyConfigDir string
	LookPath     func(binary string) bool
}

// AgentResult matches the shared JSON contract for each agent in `berth setup --json`.
type AgentResult struct {
	Agent          string `json:"agent"`
	HookInstalled  bool   `json:"hookInstalled"`
	SkillInstalled bool   `json:"skillInstalled"`
	Skipped        bool   `json:"skipped,omitempty"`
	ConfigPath     string `json:"configPath"`
	Note           string `json:"note"`
}

// Result matches the shared JSON contract for `berth setup --json`.
type Result struct {
	OK         bool          `json:"ok"`
	Action     string        `json:"action"`
	DryRun     bool          `json:"dryRun"`
	BinaryPath string        `json:"binaryPath"`
	Summary    string        `json:"summary,omitempty"`
	Agents     []AgentResult `json:"agents"`
}

type hookHandler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

type matcherGroup struct {
	Matcher string        `json:"matcher"`
	Hooks   []hookHandler `json:"hooks"`
}

// ResolveAgentPaths determines config and skill paths for an agent using explicit overrides,
// standard environment variables (CLAUDE_CONFIG_DIR, CODEX_HOME, BERTH_AGY_CONFIG_DIR), or HOME.
func ResolveAgentPaths(agent string, opts Options) (configPath string, skillPath string, err error) {
	home, homeErr := os.UserHomeDir()
	var base string

	switch agent {
	case AgentClaude:
		base = opts.ClaudeDir
		if base == "" {
			base = strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
		}
		if base == "" {
			if homeErr != nil {
				return "", "", fmt.Errorf("resolve home dir: %w", homeErr)
			}
			base = filepath.Join(home, ".claude")
		}
		return filepath.Join(base, "settings.json"), filepath.Join(base, "skills", "berth", "SKILL.md"), nil

	case AgentCodex:
		base = opts.CodexDir
		if base == "" {
			base = strings.TrimSpace(os.Getenv("CODEX_HOME"))
		}
		if base == "" {
			if homeErr != nil {
				return "", "", fmt.Errorf("resolve home dir: %w", homeErr)
			}
			base = filepath.Join(home, ".codex")
		}
		return filepath.Join(base, "hooks.json"), filepath.Join(base, "skills", "berth", "SKILL.md"), nil

	case AgentAgy:
		base = opts.AgyConfigDir
		if base == "" {
			base = strings.TrimSpace(os.Getenv("BERTH_AGY_CONFIG_DIR"))
		}
		if base == "" {
			if homeErr != nil {
				return "", "", fmt.Errorf("resolve home dir: %w", homeErr)
			}
			base = filepath.Join(home, ".gemini", "config")
		}
		return filepath.Join(base, "hooks.json"), filepath.Join(base, "skills", "berth", "SKILL.md"), nil

	default:
		return "", "", fmt.Errorf("unknown agent %q (valid: claude, codex, agy)", agent)
	}
}

// ParseAgents parses a comma-separated agent list (empty selects all three).
func ParseAgents(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return append([]string(nil), AllAgents...), nil
	}
	seen := make(map[string]bool)
	var out []string
	for _, part := range strings.Split(raw, ",") {
		name := strings.ToLower(strings.TrimSpace(part))
		if name == "" {
			continue
		}
		if name != AgentClaude && name != AgentCodex && name != AgentAgy {
			return nil, fmt.Errorf("unknown agent %q (valid: claude, codex, agy)", name)
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return append([]string(nil), AllAgents...), nil
	}
	return out, nil
}

// IsAgentPresent reports whether an agent appears to be installed on this machine,
// either via an existing config directory or a reachable CLI binary.
func IsAgentPresent(agent string, opts Options) bool {
	cfgPath, _, err := ResolveAgentPaths(agent, opts)
	if err == nil && dirExists(filepath.Dir(cfgPath)) {
		return true
	}
	binName := agentBinaryName(agent)
	if binName == "" {
		return false
	}
	if opts.LookPath != nil {
		return opts.LookPath(binName)
	}
	return defaultAgentBinaryPresent(binName)
}

func agentBinaryName(agent string) string {
	switch agent {
	case AgentClaude:
		return "claude"
	case AgentCodex:
		return "codex"
	case AgentAgy:
		return "agy"
	default:
		return ""
	}
}

func defaultAgentBinaryPresent(binName string) bool {
	if _, err := exec.LookPath(binName); err == nil {
		return true
	}
	if v := strings.TrimSpace(os.Getenv("BERTH_AGENT_LOOKUP_PATH_ONLY")); v == "1" || strings.EqualFold(v, "true") {
		return false
	}
	dirs := []string{"/opt/homebrew/bin", "/usr/local/bin"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append([]string{filepath.Join(home, ".local", "bin")}, dirs...)
	}
	for _, dir := range dirs {
		cand := filepath.Join(dir, binName)
		if fi, err := os.Stat(cand); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return true
		}
	}
	return false
}

// Run installs or removes berth hooks and skills for the requested agents without clobbering
// unrelated hooks, keys, or key ordering. When opts.Agents is empty during install, only
// agents detected on this machine are configured and absent agents are skipped cleanly.
func Run(opts Options) (Result, error) {
	explicitAgents := len(opts.Agents) > 0
	agents := opts.Agents
	if !explicitAgents {
		agents = AllAgents
	}
	binPath := opts.BinaryPath
	if binPath == "" {
		if exe, err := os.Executable(); err == nil {
			if real, err := filepath.EvalSymlinks(exe); err == nil {
				binPath = real
			} else {
				binPath = exe
			}
		} else {
			binPath = "berth"
		}
	}

	action := "install"
	if opts.Remove {
		action = "remove"
	}

	res := Result{
		OK:         true,
		Action:     action,
		DryRun:     opts.DryRun,
		BinaryPath: binPath,
		Agents:     make([]AgentResult, 0, len(agents)),
	}

	var firstErr error
	detectedCount := 0
	for _, agent := range agents {
		if !opts.Remove && !explicitAgents && !IsAgentPresent(agent, opts) {
			cfgPath, _, err := ResolveAgentPaths(agent, opts)
			if err != nil {
				res.OK = false
				if firstErr == nil {
					firstErr = err
				}
				res.Agents = append(res.Agents, AgentResult{
					Agent: agent,
					Note:  err.Error(),
				})
				continue
			}
			res.Agents = append(res.Agents, AgentResult{
				Agent:          agent,
				HookInstalled:  false,
				SkillInstalled: false,
				Skipped:        true,
				ConfigPath:     cfgPath,
				Note:           agentAbsentNote,
			})
			continue
		}
		detectedCount++
		ar, err := applyAgent(agent, binPath, opts)
		if err != nil {
			res.OK = false
			if firstErr == nil {
				firstErr = err
			}
			ar.Note = err.Error()
		}
		res.Agents = append(res.Agents, ar)
	}
	if !opts.Remove && !explicitAgents && detectedCount == 0 && firstErr == nil {
		res.Summary = noAgentsSummaryNote
	}
	return res, firstErr
}

func applyAgent(agent, binPath string, opts Options) (AgentResult, error) {
	cfgPath, skillPath, err := ResolveAgentPaths(agent, opts)
	if err != nil {
		return AgentResult{Agent: agent}, err
	}
	ar := AgentResult{
		Agent:      agent,
		ConfigPath: cfgPath,
		Note:       "",
	}

	if opts.Remove {
		if err := removeHook(agent, cfgPath, opts.DryRun); err != nil {
			return ar, err
		}
		ar.HookInstalled = false
		if !opts.NoSkills {
			if err := removeSkill(skillPath, opts.DryRun); err != nil {
				return ar, err
			}
			ar.SkillInstalled = false
		} else {
			ar.SkillInstalled = fileExists(skillPath)
		}
		return ar, nil
	}

	if err := installHook(agent, cfgPath, binPath, opts.DryRun); err != nil {
		return ar, err
	}
	ar.HookInstalled = true
	if agent == AgentCodex {
		ar.Note = codexTrustNote
	}

	if !opts.NoSkills {
		if err := installSkill(skillPath, opts.DryRun); err != nil {
			return ar, err
		}
		ar.SkillInstalled = true
	} else {
		ar.SkillInstalled = fileExists(skillPath)
	}
	return ar, nil
}

func hookCommandFor(binPath, agent string) string {
	return "'" + strings.ReplaceAll(binPath, "'", `'\''`) + "' hook " + agent
}

func installHook(agent, cfgPath, binPath string, dryRun bool) error {
	obj, err := readOrCreateObject(cfgPath)
	if err != nil {
		return err
	}

	cmdStr := hookCommandFor(binPath, agent)

	switch agent {
	case AgentClaude, AgentCodex:
		if err := upsertStandardPreToolUse(obj, "Bash", cmdStr, agent); err != nil {
			return err
		}
	case AgentAgy:
		berthEntry := map[string]any{
			"PreToolUse": []matcherGroup{
				{
					Matcher: "run_command",
					Hooks: []hookHandler{
						{Type: "command", Command: cmdStr},
					},
				},
			},
		}
		if err := obj.Set("berth", berthEntry); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported agent %q", agent)
	}

	if dryRun {
		return nil
	}
	out, err := obj.MarshalPretty()
	if err != nil {
		return err
	}
	return atomicWriteConfig(cfgPath, out)
}

func removeHook(agent, cfgPath string, dryRun bool) error {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read %s: %w", cfgPath, err)
	}
	obj, err := ParseOrderedObject(raw)
	if err != nil {
		return fmt.Errorf("parse %s: %w", cfgPath, err)
	}

	changed := false
	switch agent {
	case AgentClaude, AgentCodex:
		changed, err = removeStandardPreToolUse(obj, agent)
		if err != nil {
			return err
		}
	case AgentAgy:
		changed = obj.Delete("berth")
	default:
		return fmt.Errorf("unsupported agent %q", agent)
	}

	if !changed || dryRun {
		return nil
	}
	out, err := obj.MarshalPretty()
	if err != nil {
		return err
	}
	return atomicWriteConfig(cfgPath, out)
}

// upsertStandardPreToolUse inserts or updates berth's PreToolUse hook entry inside
// {"hooks":{"PreToolUse":[...]}} while preserving all sibling hooks and key order.
func upsertStandardPreToolUse(root *OrderedObject, matcher, cmdStr, agent string) error {
	hooksObj := NewOrderedObject()
	if rawHooks, ok := root.Get("hooks"); ok {
		parsed, err := ParseOrderedObject(rawHooks)
		if err != nil {
			return fmt.Errorf("parse hooks object: %w", err)
		}
		hooksObj = parsed
	}

	var groups []json.RawMessage
	if rawPre, ok := hooksObj.Get("PreToolUse"); ok {
		if err := json.Unmarshal(rawPre, &groups); err != nil {
			return fmt.Errorf("parse hooks.PreToolUse: %w", err)
		}
	}

	newHandler := hookHandler{Type: "command", Command: cmdStr}
	updated := false

	for i, rawGroup := range groups {
		grpObj, err := ParseOrderedObject(rawGroup)
		if err != nil {
			continue
		}
		rawHandlers, ok := grpObj.Get("hooks")
		if !ok {
			continue
		}
		var handlers []json.RawMessage
		if err := json.Unmarshal(rawHandlers, &handlers); err != nil {
			continue
		}
		groupModified := false
		for j, rh := range handlers {
			if isBerthHookHandler(rh, agent) {
				b, err := json.Marshal(newHandler)
				if err != nil {
					return err
				}
				handlers[j] = b
				groupModified = true
				updated = true
			}
		}
		if groupModified {
			if err := grpObj.Set("hooks", handlers); err != nil {
				return err
			}
			b, err := grpObj.MarshalJSON()
			if err != nil {
				return err
			}
			groups[i] = b
		}
	}

	if !updated {
		entry := matcherGroup{
			Matcher: matcher,
			Hooks:   []hookHandler{newHandler},
		}
		b, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		groups = append(groups, b)
	}

	if err := hooksObj.Set("PreToolUse", groups); err != nil {
		return err
	}
	hooksBytes, err := hooksObj.MarshalJSON()
	if err != nil {
		return err
	}
	root.SetRaw("hooks", hooksBytes)
	return nil
}

// removeStandardPreToolUse removes only berth handlers from hooks.PreToolUse.
// Sibling handlers in the same matcher group and sibling groups stay intact.
func removeStandardPreToolUse(root *OrderedObject, agent string) (bool, error) {
	rawHooks, ok := root.Get("hooks")
	if !ok {
		return false, nil
	}
	hooksObj, err := ParseOrderedObject(rawHooks)
	if err != nil {
		return false, fmt.Errorf("parse hooks object: %w", err)
	}
	rawPre, ok := hooksObj.Get("PreToolUse")
	if !ok {
		return false, nil
	}
	var groups []json.RawMessage
	if err := json.Unmarshal(rawPre, &groups); err != nil {
		return false, fmt.Errorf("parse hooks.PreToolUse: %w", err)
	}

	changed := false
	keptGroups := make([]json.RawMessage, 0, len(groups))
	for _, rawGroup := range groups {
		grpObj, err := ParseOrderedObject(rawGroup)
		if err != nil {
			keptGroups = append(keptGroups, rawGroup)
			continue
		}
		rawHandlers, ok := grpObj.Get("hooks")
		if !ok {
			keptGroups = append(keptGroups, rawGroup)
			continue
		}
		var handlers []json.RawMessage
		if err := json.Unmarshal(rawHandlers, &handlers); err != nil {
			keptGroups = append(keptGroups, rawGroup)
			continue
		}
		keptHandlers := make([]json.RawMessage, 0, len(handlers))
		groupChanged := false
		for _, rh := range handlers {
			if isBerthHookHandler(rh, agent) {
				groupChanged = true
				changed = true
				continue
			}
			keptHandlers = append(keptHandlers, rh)
		}
		if !groupChanged {
			keptGroups = append(keptGroups, rawGroup)
			continue
		}
		if len(keptHandlers) == 0 {
			continue
		}
		if err := grpObj.Set("hooks", keptHandlers); err != nil {
			return false, err
		}
		b, err := grpObj.MarshalJSON()
		if err != nil {
			return false, err
		}
		keptGroups = append(keptGroups, b)
	}

	if !changed {
		return false, nil
	}
	if len(keptGroups) == 0 {
		hooksObj.Delete("PreToolUse")
	} else {
		if err := hooksObj.Set("PreToolUse", keptGroups); err != nil {
			return false, err
		}
	}
	if hooksObj.Len() == 0 {
		root.Delete("hooks")
	} else {
		hooksBytes, err := hooksObj.MarshalJSON()
		if err != nil {
			return false, err
		}
		root.SetRaw("hooks", hooksBytes)
	}
	return true, nil
}

func isBerthHookHandler(raw json.RawMessage, agent string) bool {
	var h hookHandler
	if err := json.Unmarshal(raw, &h); err != nil {
		return false
	}
	bin, matched := extractBerthHookCommand(h.Command, agent)
	return matched && bin != ""
}

// extractBerthHookCommand parses commands like `'/path/to/berth' hook claude` or `berth hook agy`
// and returns the configured binary path if it is a berth hook for agent.
func extractBerthHookCommand(cmd, agent string) (string, bool) {
	suffix := " hook " + agent
	trimmed := strings.TrimSpace(cmd)
	if !strings.HasSuffix(trimmed, suffix) {
		return "", false
	}
	binPart := strings.TrimSpace(strings.TrimSuffix(trimmed, suffix))
	if binPart == "" {
		return "", false
	}
	binPath := unquoteShellToken(binPart)
	if filepath.Base(binPath) != "berth" {
		return "", false
	}
	return binPath, true
}

func unquoteShellToken(tok string) string {
	if len(tok) >= 2 && tok[0] == '\'' && tok[len(tok)-1] == '\'' {
		inner := tok[1 : len(tok)-1]
		return strings.ReplaceAll(inner, `'\''`, `'`)
	}
	if len(tok) >= 2 && tok[0] == '"' && tok[len(tok)-1] == '"' {
		return tok[1 : len(tok)-1]
	}
	return tok
}

func installSkill(skillPath string, dryRun bool) error {
	if dryRun {
		return nil
	}
	return atomicWriteConfig(skillPath, skills.BerthSkillMD)
}

func removeSkill(skillPath string, dryRun bool) error {
	if dryRun {
		return nil
	}
	if err := os.Remove(skillPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", skillPath, err)
	}
	// Remove empty skills/berth directory only (never parent skills/).
	dir := filepath.Dir(skillPath)
	if filepath.Base(dir) == "berth" {
		_ = os.Remove(dir)
	}
	return nil
}

func readOrCreateObject(path string) (*OrderedObject, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return NewOrderedObject(), nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	obj, err := ParseOrderedObject(raw)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return obj, nil
}

func atomicWriteConfig(target string, data []byte) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	perm := os.FileMode(0o644)
	if fi, err := os.Stat(target); err == nil {
		perm = fi.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, ".berth-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}
