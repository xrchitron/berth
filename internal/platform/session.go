package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var knownAgentNames = map[string]bool{
	"claude":      true,
	"codex":       true,
	"agy":         true,
	"antigravity": true,
}

var knownShellNames = map[string]bool{
	"sh":     true,
	"bash":   true,
	"zsh":    true,
	"fish":   true,
	"ksh":    true,
	"tcsh":   true,
	"csh":    true,
	"dash":   true,
	"ash":    true,
	"nu":     true,
	"elvish": true,
}

// SessionInfo identifies the caller's logical session (for lease inheritance)
// and optional OS owner process (whose exit auto-releases non-detached acquire leases).
type SessionInfo struct {
	ID            string
	OwnerPID      int
	OwnerPIDStart string
}

// ProcessInfo captures the process attributes needed to classify session ancestors.
type ProcessInfo struct {
	PPID      int
	TTY       string
	Comm      string
	Args      string
	StartTime string
}

// DetectSession returns BERTH_SESSION if set, otherwise the auto-detected session ID
// ("<agent>:<pid>|<lstart>" or "shell:<pid>|<lstart>").
func DetectSession() string {
	return DetectSessionInfo().ID
}

// DetectSessionInfo resolves the caller's logical session ID and owning ancestor PID+lstart.
// When BERTH_SESSION is explicitly set, ID preserves BERTH_SESSION while OwnerPID/OwnerPIDStart
// still reflect the live owning ancestor (if any) unless the caller opts into --detached.
func DetectSessionInfo() SessionInfo {
	info := FindSessionInfo(os.Getpid(), lookupProcessDetails)
	if env := strings.TrimSpace(os.Getenv("BERTH_SESSION")); env != "" {
		info.ID = env
	}
	return info
}

// FindAgentSession walks parent PIDs using lookup until it hits a recognized agent process.
func FindAgentSession(startPID int, lookup func(pid int) (ppid int, comm string, startTime string, ok bool)) string {
	pid := startPID
	visited := make(map[int]bool)
	for pid > 1 && !visited[pid] {
		visited[pid] = true
		ppid, comm, startTime, ok := lookup(pid)
		if !ok {
			return ""
		}
		base := strings.ToLower(filepath.Base(strings.TrimSpace(comm)))
		if knownAgentNames[base] {
			return fmt.Sprintf("%s:%d|%s", base, pid, startTime)
		}
		if ppid <= 1 || ppid == pid {
			return ""
		}
		pid = ppid
	}
	return ""
}

// FindSessionInfo walks parent PIDs using lookup to find the session owner:
//   - Tier 1: nearest known coding agent (claude, codex, agy, antigravity).
//   - Tier 2: nearest interactive/login shell with a controlling TTY (excluding -c,
//     --command, -s, and script invocations so ephemeral tool subshells never match).
//   - None (e.g. launchd, cron, headless CI): zero SessionInfo (OwnerPID == 0).
func FindSessionInfo(startPID int, lookup func(pid int) (ProcessInfo, bool)) SessionInfo {
	pid := startPID
	visited := make(map[int]bool)
	var shellMatch SessionInfo

	for pid > 1 && !visited[pid] {
		visited[pid] = true
		p, ok := lookup(pid)
		if !ok {
			break
		}
		base := normalizeCommBase(p.Comm)
		if knownAgentNames[base] {
			return SessionInfo{
				ID:            fmt.Sprintf("%s:%d|%s", base, pid, p.StartTime),
				OwnerPID:      pid,
				OwnerPIDStart: p.StartTime,
			}
		}
		if shellMatch.OwnerPID == 0 && isInteractiveShell(p) {
			shellMatch = SessionInfo{
				ID:            fmt.Sprintf("shell:%d|%s", pid, p.StartTime),
				OwnerPID:      pid,
				OwnerPIDStart: p.StartTime,
			}
		}
		if p.PPID <= 1 || p.PPID == pid {
			break
		}
		pid = p.PPID
	}
	return shellMatch
}

func normalizeCommBase(comm string) string {
	trimmed := strings.TrimSpace(comm)
	trimmed = strings.TrimPrefix(trimmed, "-")
	base := filepath.Base(trimmed)
	base = strings.TrimPrefix(base, "-")
	return strings.ToLower(base)
}

func isKnownShellComm(comm string) bool {
	return knownShellNames[normalizeCommBase(comm)]
}

func hasControllingTTY(tty string) bool {
	t := strings.TrimSpace(tty)
	return t != "" && t != "?" && t != "??" && t != "-"
}

// isInteractiveShell returns true only for interactive/login shell sessions with a real TTY
// and no one-shot command flags (-c, -lc, --command, -s) or positional script file operand.
func isInteractiveShell(p ProcessInfo) bool {
	if !isKnownShellComm(p.Comm) || !hasControllingTTY(p.TTY) {
		return false
	}
	argsStr := strings.TrimSpace(p.Args)
	if argsStr == "" {
		return false
	}

	restStr := stripArgv0(argsStr, strings.TrimSpace(p.Comm))
	rest := strings.Fields(restStr)

	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if tok == "--" || tok == "-" {
			// Any operand after `--` is a script path or non-interactive argument.
			return i == len(rest)-1
		}
		if strings.HasPrefix(tok, "--") {
			if tok == "--command" || strings.HasPrefix(tok, "--command=") ||
				tok == "--commands" || strings.HasPrefix(tok, "--commands=") {
				return false
			}
			// Options that consume the next token as a value rather than a script path.
			if tok == "--rcfile" || tok == "--init-file" || tok == "--config" || tok == "--env-config" || tok == "--init-command" {
				i++
			}
			continue
		}
		if strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "+") {
			if tok == "-o" || tok == "+o" || tok == "-C" {
				i++
				continue
			}
			if strings.HasPrefix(tok, "-") {
				for _, r := range tok[1:] {
					if r == 'c' || r == 's' {
						return false
					}
				}
			}
			continue
		}
		// Positional operand (e.g. `./scripts/up.sh`): non-interactive script execution.
		return false
	}
	return true
}

func stripArgv0(argsStr, comm string) string {
	if comm != "" && strings.HasPrefix(argsStr, comm) {
		rem := argsStr[len(comm):]
		if rem == "" {
			return ""
		}
		if rem[0] == ' ' || rem[0] == '\t' {
			return strings.TrimSpace(rem)
		}
	}
	idx := strings.IndexAny(argsStr, " \t")
	if idx < 0 {
		return ""
	}
	return strings.TrimSpace(argsStr[idx:])
}
