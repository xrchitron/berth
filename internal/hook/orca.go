package hook

import "encoding/json"

type orcaPayload struct {
	Agent       string         `json:"agent"`
	WorkspaceID string         `json:"workspaceId"`
	TerminalID  string         `json:"terminalId"`
	Tool        string         `json:"tool"`
	Input       map[string]any `json:"input"`
	Cwd         string         `json:"cwd"`
}

type orcaOutput struct {
	Rewritten bool           `json:"rewritten"`
	Input     map[string]any `json:"input,omitempty"`
}

// HandleOrca implements the shared JSON contract between the Orca plugin's
// `agent.tool.before` hook and `berth hook orca`.
// Unchanged: {"rewritten":false}
// Rewritten: {"rewritten":true,"input":{"command":"...","timeout":600000}}
func HandleOrca(stdin []byte, opts AdapterOptions) ([]byte, error) {
	unchanged, _ := marshalJSONNoEscape(orcaOutput{Rewritten: false})

	var in orcaPayload
	if err := json.Unmarshal(stdin, &in); err != nil {
		return unchanged, nil
	}
	if in.Tool != "Bash" || in.Input == nil {
		return unchanged, nil
	}
	command, _ := in.Input["command"].(string)
	if command == "" {
		return unchanged, nil
	}

	cwd := in.Cwd
	if cwd == "" {
		if icwd, ok := in.Input["cwd"].(string); ok {
			cwd = icwd
		}
	}

	source := in.Agent
	if source == "" {
		source = "orca"
	}

	origTimeoutMs := extractIntField(in.Input, "timeout")
	newToolTimeoutMs, cmdTimeout, waitBudget := splitToolTimeout(origTimeoutMs)

	res := Rewrite(command, RewriteOptions{
		Binary:     opts.Binary,
		Source:     source,
		Cwd:        cwd,
		Wait:       waitBudget,
		Timeout:    cmdTimeout,
		DisableEnv: opts.DisableEnv || isBerthDisabledEnv(),
	})
	if !res.Rewritten {
		return unchanged, nil
	}

	updated := cloneMap(in.Input)
	updated["command"] = res.Command
	updated["timeout"] = newToolTimeoutMs

	return marshalJSONNoEscape(orcaOutput{
		Rewritten: true,
		Input:     updated,
	})
}
