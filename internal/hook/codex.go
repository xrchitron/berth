package hook

import "encoding/json"

type codexPayload struct {
	ToolName       string         `json:"tool_name"`
	ToolInput      map[string]any `json:"tool_input"`
	PermissionMode string         `json:"permission_mode"`
	Cwd            string         `json:"cwd"`
}

// HandleCodex processes a Codex PreToolUse Bash hook payload.
// Rewrites ONLY when permission_mode == "bypassPermissions" so Berth never
// auto-approves commands when user permission prompts are enabled.
func HandleCodex(stdin []byte, opts AdapterOptions) ([]byte, error) {
	var in codexPayload
	if err := json.Unmarshal(stdin, &in); err != nil {
		return nil, nil
	}
	if in.ToolName != "Bash" || in.PermissionMode != "bypassPermissions" || in.ToolInput == nil {
		return nil, nil
	}
	command, _ := in.ToolInput["command"].(string)
	if command == "" {
		return nil, nil
	}

	res := Rewrite(command, RewriteOptions{
		Binary:     opts.Binary,
		Source:     "codex",
		Cwd:        in.Cwd,
		DisableEnv: opts.DisableEnv || isBerthDisabledEnv(),
	})
	if !res.Rewritten {
		return nil, nil
	}

	updated := cloneMap(in.ToolInput)
	updated["command"] = res.Command

	out := claudeOutput{
		HookSpecificOutput: claudeHookSpecificOutput{
			HookEventName:      "PreToolUse",
			PermissionDecision: "allow",
			UpdatedInput:       updated,
		},
	}
	return marshalJSONNoEscape(out)
}
