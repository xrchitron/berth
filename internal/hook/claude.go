package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"time"
)

const (
	claudeDefaultTimeoutMs = 120_000
	claudeMaxTimeoutMs     = 600_000
	claudeWaitHeadroomMs   = 5_000
	claudeMaxWaitMs        = 1_800_000
)

// AdapterOptions holds runtime overrides shared by all hook adapters (also used by tests).
type AdapterOptions struct {
	Binary     string
	DisableEnv bool
}

type claudePayload struct {
	ToolName  string         `json:"tool_name"`
	ToolInput map[string]any `json:"tool_input"`
	Cwd       string         `json:"cwd"`
}

type claudeOutput struct {
	HookSpecificOutput claudeHookSpecificOutput `json:"hookSpecificOutput"`
}

type claudeHookSpecificOutput struct {
	HookEventName      string         `json:"hookEventName"`
	PermissionDecision string         `json:"permissionDecision,omitempty"`
	UpdatedInput       map[string]any `json:"updatedInput"`
}

// HandleClaude processes a Claude Code PreToolUse Bash hook payload.
// Returns nil bytes on pass-through so the CLI exits 0 with empty stdout.
func HandleClaude(stdin []byte, opts AdapterOptions) ([]byte, error) {
	var in claudePayload
	if err := json.Unmarshal(stdin, &in); err != nil {
		return nil, nil
	}
	if in.ToolName != "Bash" || in.ToolInput == nil {
		return nil, nil
	}
	command, _ := in.ToolInput["command"].(string)
	if command == "" {
		return nil, nil
	}

	origTimeoutMs := extractIntField(in.ToolInput, "timeout")
	newToolTimeoutMs, cmdTimeout, waitBudget := splitToolTimeout(origTimeoutMs)

	res := Rewrite(command, RewriteOptions{
		Binary:     opts.Binary,
		Source:     "claude",
		Cwd:        in.Cwd,
		Wait:       waitBudget,
		Timeout:    cmdTimeout,
		DisableEnv: opts.DisableEnv || isBerthDisabledEnv(),
	})
	if !res.Rewritten {
		return nil, nil
	}

	updated := cloneMap(in.ToolInput)
	updated["command"] = res.Command
	updated["timeout"] = newToolTimeoutMs

	out := claudeOutput{
		HookSpecificOutput: claudeHookSpecificOutput{
			HookEventName: "PreToolUse",
			UpdatedInput:  updated,
		},
	}
	return marshalJSONNoEscape(out)
}

// marshalJSONNoEscape serializes v without HTML-escaping shell operators like &&, <, and >.
func marshalJSONNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// splitToolTimeout raises the tool timeout to at least 600,000 ms (10m),
// preserves the original command timeout as --timeout, and gives --wait an explicit
// budget strictly shorter than the tool timeout so berth exits 75 before the tool hard-kills.
func splitToolTimeout(origTimeoutMs int) (newToolTimeoutMs int, cmdTimeout time.Duration, waitBudget time.Duration) {
	if origTimeoutMs <= 0 {
		origTimeoutMs = claudeDefaultTimeoutMs
	}
	newToolTimeoutMs = origTimeoutMs
	if newToolTimeoutMs < claudeMaxTimeoutMs {
		newToolTimeoutMs = claudeMaxTimeoutMs
	}
	cmdTimeout = time.Duration(origTimeoutMs) * time.Millisecond

	maxWaitMs := newToolTimeoutMs - claudeWaitHeadroomMs
	if maxWaitMs > claudeMaxWaitMs {
		maxWaitMs = claudeMaxWaitMs
	}
	remMs := newToolTimeoutMs - origTimeoutMs
	if remMs <= 0 || remMs > maxWaitMs {
		remMs = maxWaitMs
	}
	if remMs > 0 {
		waitBudget = time.Duration(remMs) * time.Millisecond
	}
	return newToolTimeoutMs, cmdTimeout, waitBudget
}

func extractIntField(m map[string]any, key string) int {
	raw, ok := m[key]
	if !ok || raw == nil {
		return 0
	}
	switch v := raw.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n)
		}
	}
	return 0
}

func cloneMap(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src)+2)
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func isBerthDisabledEnv() bool {
	v := os.Getenv("BERTH_DISABLE")
	return v == "1" || v == "true" || v == "TRUE"
}
