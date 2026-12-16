//go:build darwin || linux

package platform

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// ListProcessTree returns rootPID followed by all live descendant PIDs.
func ListProcessTree(rootPID int) []int {
	if rootPID <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=").Output()
	if err != nil {
		if unix.Kill(rootPID, 0) == nil {
			return []int{rootPID}
		}
		return nil
	}

	children := make(map[int][]int)
	exists := make(map[int]bool)
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 0 {
			continue
		}
		exists[pid] = true
		children[ppid] = append(children[ppid], pid)
	}
	if !exists[rootPID] {
		return nil
	}

	queue := []int{rootPID}
	seen := map[int]bool{rootPID: true}
	var tree []int
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		tree = append(tree, p)
		for _, ch := range children[p] {
			if !seen[ch] {
				seen[ch] = true
				queue = append(queue, ch)
			}
		}
	}
	return tree
}

// PidStartTime returns a locale-independent process start timestamp (LC_ALL=C ps -o lstart=).
func PidStartTime(pid int) (string, error) {
	if pid <= 0 {
		return "", fmt.Errorf("invalid pid %d", pid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(out))
	if s == "" {
		return "", fmt.Errorf("process %d not found", pid)
	}
	return s, nil
}

// IsProcessAlive verifies that pid is alive and (if expectedStart is non-empty) matches its start time
// to prevent false positives after PID reuse or host reboot.
func IsProcessAlive(pid int, expectedStart string) bool {
	if pid <= 0 {
		return false
	}
	if expectedStart != "" {
		actual, err := PidStartTime(pid)
		return err == nil && actual == expectedStart
	}
	return unix.Kill(pid, 0) == nil
}

func lookupProcessInfo(pid int) (ppid int, comm string, startTime string, ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-o", "ppid=,comm=", "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return 0, "", "", false
	}
	line := strings.TrimSpace(string(out))
	if line == "" {
		return 0, "", "", false
	}
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return 0, "", "", false
	}
	p, err := strconv.Atoi(fields[0])
	if err != nil {
		return 0, "", "", false
	}
	c := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
	st, err := PidStartTime(pid)
	if err != nil {
		return 0, "", "", false
	}
	return p, c, st, true
}

// ApplyBackgroundPriority sets nice +10 on a child process group so interactive tools stay responsive.
func ApplyBackgroundPriority(pgid int) error {
	if pgid <= 0 {
		return nil
	}
	return unix.Setpriority(unix.PRIO_PGRP, pgid, 10)
}

// TerminateProcessTree sends SIGTERM to the process group and any escaped descendants,
// waits up to grace, then sends SIGKILL to any survivors.
func TerminateProcessTree(rootPID int, pgid int, grace time.Duration) {
	if grace <= 0 {
		grace = 3 * time.Second
	}
	pids := ListProcessTree(rootPID)
	if pgid > 0 {
		_ = unix.Kill(-pgid, unix.SIGTERM)
	}
	for _, pid := range pids {
		_ = unix.Kill(pid, unix.SIGTERM)
	}

	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		remaining := ListProcessTree(rootPID)
		if len(remaining) == 0 && (pgid <= 0 || unix.Kill(-pgid, 0) != nil) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}

	if pgid > 0 {
		_ = unix.Kill(-pgid, unix.SIGKILL)
	}
	for _, pid := range ListProcessTree(rootPID) {
		_ = unix.Kill(pid, unix.SIGKILL)
	}
}

// ListRunningTestProcesses finds active node/bun jest, vitest, or playwright processes.
func ListRunningTestProcesses() []RunningProcess {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,etime=,command=").Output()
	if err != nil {
		return nil
	}
	var procs []RunningProcess
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 3 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		bin := filepath.Base(fields[2])
		if bin != "node" && bin != "bun" {
			continue
		}
		cmdText := strings.Join(fields[2:], " ")
		lower := strings.ToLower(cmdText)
		if !strings.Contains(lower, "jest") && !strings.Contains(lower, "vitest") && !strings.Contains(lower, "playwright") {
			continue
		}
		if len(cmdText) > 140 {
			cmdText = cmdText[:140]
		}
		procs = append(procs, RunningProcess{
			PID:     pid,
			Elapsed: fields[1],
			Command: cmdText,
		})
	}
	return procs
}

// ListDockerComposeProjects summarizes running docker compose projects.
func ListDockerComposeProjects() ([]ComposeProject, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "ps",
		"--filter", "label=com.docker.compose.project",
		"--format", `{{.Label "com.docker.compose.project"}}|{{.Status}}`).CombinedOutput()
	if err != nil {
		firstLine := strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)[0]
		if firstLine == "" {
			firstLine = err.Error()
		}
		return nil, fmt.Errorf("%s", firstLine)
	}

	counts := make(map[string]int)
	oldest := make(map[string]string)
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 2)
		if len(parts) != 2 || parts[0] == "" {
			continue
		}
		counts[parts[0]]++
		// docker ps lists newest first, so the last status seen is the oldest container.
		oldest[parts[0]] = parts[1]
	}

	projects := make([]ComposeProject, 0, len(counts))
	for name, cnt := range counts {
		projects = append(projects, ComposeProject{
			Project:      name,
			Containers:   cnt,
			OldestStatus: oldest[name],
		})
	}
	sort.Slice(projects, func(i, j int) bool { return projects[i].Project < projects[j].Project })
	return projects, nil
}
