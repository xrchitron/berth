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

// DetectSession returns BERTH_SESSION if set, otherwise walks the ppid chain to find
// the nearest claude, codex, agy, or antigravity ancestor ("<name>:<pid>|<lstart>").
func DetectSession() string {
	if env := strings.TrimSpace(os.Getenv("BERTH_SESSION")); env != "" {
		return env
	}
	return FindAgentSession(os.Getpid(), lookupProcessInfo)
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
