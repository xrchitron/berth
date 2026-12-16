//go:build darwin || linux

package platform

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

// MaxNiceValue returns the highest allowed POSIX nice value on this OS (19 on Linux, 20 on macOS).
func MaxNiceValue() int {
	if runtime.GOOS == "linux" {
		return 19
	}
	return 20
}

// CurrentProcessNice returns the current process's normalized nice value (-20..20).
// On Linux, unix.Getpriority invokes raw SYS_GETPRIORITY which returns 1..40 (20 - nice).
func CurrentProcessNice() (int, error) {
	return normalizedGetpriority(unix.PRIO_PROCESS, 0)
}

func normalizedGetpriority(which, who int) (int, error) {
	raw, err := unix.Getpriority(which, who)
	if err != nil {
		return 0, err
	}
	if runtime.GOOS == "linux" {
		return 20 - raw, nil
	}
	return raw, nil
}

// ApplyBackgroundPriority raises the nice value on a child process group by niceDelta (1..20).
// When niceDelta <= 0, OS scheduling priority is left untouched so Apple Silicon P-core eligibility
// is preserved by default.
func ApplyBackgroundPriority(pgid int, niceDelta int) error {
	if pgid <= 0 || niceDelta <= 0 {
		return nil
	}
	cur, err := normalizedGetpriority(unix.PRIO_PGRP, pgid)
	if err != nil {
		cur = 0
	}
	target := cur + niceDelta
	if maxNice := MaxNiceValue(); target > maxNice {
		target = maxNice
	}
	return unix.Setpriority(unix.PRIO_PGRP, pgid, target)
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

// ListRunningTestProcesses finds active test runner processes across ecosystems
// (Node/Bun jest/vitest/playwright, Go test, Cargo/rustc, pytest, xcodebuild, swift-test, java/gradle, rspec).
func ListRunningTestProcesses() []RunningProcess {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,etime=,command=").Output()
	if err != nil {
		return nil
	}
	return parseRunningTestProcesses(string(out), os.Getpid())
}

func parseRunningTestProcesses(psOutput string, selfPID int) []RunningProcess {
	var procs []RunningProcess
	for _, line := range strings.Split(psOutput, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 3 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid == selfPID {
			continue
		}
		argv := fields[2:]
		if !isObservedTestProcess(argv) {
			continue
		}
		cmdText := strings.Join(argv, " ")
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

func isObservedTestProcess(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	rawBin := argv[0]
	bin := strings.ToLower(filepath.Base(rawBin))
	cmdText := strings.ToLower(strings.Join(argv, " "))

	switch bin {
	case "berth", "ps", "grep", "egrep", "fgrep", "rg", "sh", "bash", "zsh", "fish":
		return false
	case "node", "bun":
		return strings.Contains(cmdText, "jest") || strings.Contains(cmdText, "vitest") || strings.Contains(cmdText, "playwright")
	case "jest", "vitest", "playwright", "pytest", "py.test", "rspec", "swift-test", "xctest", "rustc":
		return true
	case "go":
		return len(argv) >= 2 && argv[1] == "test"
	case "cargo":
		for _, a := range argv[1:] {
			if strings.HasPrefix(a, "-") {
				continue
			}
			return a == "test" || a == "t" || a == "build" || a == "b"
		}
		return false
	case "xcodebuild":
		return strings.Contains(cmdText, " test") || strings.Contains(cmdText, " build") || strings.Contains(cmdText, " archive")
	case "swift":
		for _, a := range argv[1:] {
			if strings.HasPrefix(a, "-") {
				continue
			}
			return a == "test" || a == "build"
		}
		return false
	case "gradle", "gradlew":
		return true
	case "java":
		return strings.Contains(cmdText, "gradle") || strings.Contains(cmdText, "junit") ||
			strings.Contains(cmdText, "surefire") || strings.Contains(cmdText, "maven")
	case "ruby":
		return strings.Contains(cmdText, "rspec")
	}

	if strings.HasPrefix(bin, "python") {
		return strings.Contains(cmdText, "-m pytest") || strings.Contains(cmdText, "/pytest") || strings.Contains(cmdText, " pytest")
	}
	// Compiled Go test binaries end in `.test` (e.g. /tmp/go-build.../gate.test -test.v).
	if strings.HasSuffix(bin, ".test") {
		return true
	}
	// Compiled Cargo test binaries run from target/{debug,release}/deps/.
	if strings.Contains(rawBin, "/target/debug/deps/") || strings.Contains(rawBin, "/target/release/deps/") {
		return true
	}
	return false
}

// ListDockerComposeProjects summarizes running docker or podman compose projects.
// Returns ErrContainerRuntimeNotInstalled when neither docker nor podman CLI exists on PATH.
func ListDockerComposeProjects() ([]ComposeProject, error) {
	runtimeName := ""
	runtimeBin := ""
	for _, cand := range []string{"docker", "podman"} {
		if p, err := exec.LookPath(cand); err == nil {
			runtimeName = cand
			runtimeBin = p
			break
		}
	}
	if runtimeBin == "" {
		return nil, ErrContainerRuntimeNotInstalled
	}

	formatTpl := `{{.Label "com.docker.compose.project"}}|{{.Status}}`
	if runtimeName == "podman" {
		formatTpl = `{{index .Labels "com.docker.compose.project"}}|{{.Status}}`
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, runtimeBin, "ps",
		"--filter", "label=com.docker.compose.project",
		"--format", formatTpl).CombinedOutput()
	if err != nil {
		firstLine := firstNonEmptyLine(string(out))
		if firstLine == "" {
			firstLine = firstNonEmptyLine(err.Error())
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
		// docker/podman ps lists newest first, so the last status seen is the oldest container.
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

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}
