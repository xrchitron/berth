package hook

import (
	"encoding/json"
	"path/filepath"
)

type agyPayload struct {
	ToolName       string       `json:"toolName"`
	ToolCall       *agyToolCall `json:"toolCall"`
	Cwd            string       `json:"cwd"`
	ConversationID string       `json:"conversationId"`
}

type agyToolCall struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

type agyOutput struct {
	Decision  string            `json:"decision"`
	Overwrite map[string]string `json:"overwrite"`
}

// HandleAgy processes an Antigravity PreToolUse run_command hook payload.
// Pass-through returns nil bytes (exit 0 with completely empty stdout).
// Rewritten commands emit decision="ask" with overwrite.CommandLine so Antigravity
// applies its own permission rules and approval cache rather than auto-allowing.
func HandleAgy(stdin []byte, opts AdapterOptions) ([]byte, error) {
	var in agyPayload
	if err := json.Unmarshal(stdin, &in); err != nil {
		return nil, nil
	}

	toolName := in.ToolName
	var args map[string]any
	if in.ToolCall != nil {
		if in.ToolCall.Name != "" {
			toolName = in.ToolCall.Name
		}
		args = in.ToolCall.Args
	}
	if toolName != "run_command" || args == nil {
		return nil, nil
	}

	command, _ := args["CommandLine"].(string)
	if command == "" {
		return nil, nil
	}

	cwd := in.Cwd
	if argCwd, ok := args["Cwd"].(string); ok && argCwd != "" {
		if filepath.IsAbs(argCwd) || cwd == "" {
			cwd = argCwd
		} else {
			cwd = filepath.Join(cwd, argCwd)
		}
	}

	res := Rewrite(command, RewriteOptions{
		Binary:     opts.Binary,
		Source:     "agy",
		Cwd:        cwd,
		DisableEnv: opts.DisableEnv || isBerthDisabledEnv(),
	})
	if !res.Rewritten {
		return nil, nil
	}

	out := agyOutput{
		Decision: "ask",
		Overwrite: map[string]string{
			"CommandLine": res.Command,
		},
	}
	return marshalJSONNoEscape(out)
}
