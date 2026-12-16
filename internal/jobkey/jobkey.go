package jobkey

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	lineColSuffixRe = regexp.MustCompile(`:\d+(?::\d+)?$`)
	tempPathRe      = regexp.MustCompile(`^(/tmp/|/private/tmp/|/var/folders/|/private/var/folders/)`)
)

// Build produces a cross-worktree learning key and normalized command label.
// Inside a git repository it keys on the shared git common dir so sibling worktrees
// share learned P90 memory weights.
func Build(cwd string, asLabel string, argv []string) (key string, normalizedLabel string) {
	rawLabel := strings.TrimSpace(asLabel)
	if rawLabel == "" {
		rawLabel = strings.Join(argv, " ")
	}
	normalizedLabel = NormalizeLabel(rawLabel)
	if normalizedLabel == "" {
		normalizedLabel = "unknown"
	}

	absCwd := resolveAbsPath(cwd)
	if commonDir, topLevel, ok := gitCommonAndTopLevel(absCwd); ok {
		relDir, err := filepath.Rel(topLevel, absCwd)
		if err != nil || relDir == "" {
			relDir = "."
		}
		relDir = filepath.ToSlash(relDir)
		return fmt.Sprintf("git:%s\n%s\n%s", commonDir, relDir, normalizedLabel), normalizedLabel
	}
	return fmt.Sprintf("dir:%s\n%s", absCwd, normalizedLabel), normalizedLabel
}

// NormalizeLabel strips per-run ephemeral fragments (line numbers, temp paths) while keeping
// the tool, subcommand, and relative config/target names intact.
func NormalizeLabel(raw string) string {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return ""
	}
	out := make([]string, 0, len(fields))
	for _, tok := range fields {
		if tempPathRe.MatchString(tok) {
			out = append(out, "<tmp>")
			continue
		}
		tok = lineColSuffixRe.ReplaceAllString(tok, "")
		out = append(out, tok)
	}
	return strings.Join(out, " ")
}

// ShortDisplay formats a full learning key into a compact "repo · command" string for CLI/UI tables.
func ShortDisplay(key string) string {
	parts := strings.Split(key, "\n")
	switch {
	case strings.HasPrefix(key, "git:") && len(parts) >= 3:
		common := strings.TrimPrefix(parts[0], "git:")
		repoName := filepath.Base(filepath.Dir(common))
		if filepath.Base(common) != ".git" {
			repoName = filepath.Base(common)
		}
		rel := parts[1]
		cmd := parts[2]
		if rel != "." && rel != "" {
			return fmt.Sprintf("%s/%s · %s", repoName, rel, cmd)
		}
		return fmt.Sprintf("%s · %s", repoName, cmd)
	case strings.HasPrefix(key, "dir:") && len(parts) >= 2:
		dirName := filepath.Base(strings.TrimPrefix(parts[0], "dir:"))
		return fmt.Sprintf("%s · %s", dirName, parts[1])
	default:
		return key
	}
}

func resolveAbsPath(dir string) string {
	if dir == "" {
		dir = "."
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

func gitCommonAndTopLevel(absCwd string) (commonDir, topLevel string, ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", absCwd, "rev-parse", "--git-common-dir", "--show-toplevel").Output()
	if err != nil {
		return "", "", false
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 {
		return "", "", false
	}
	rawCommon := strings.TrimSpace(lines[0])
	rawTop := strings.TrimSpace(lines[1])
	if !filepath.IsAbs(rawCommon) {
		rawCommon = filepath.Join(absCwd, rawCommon)
	}
	return resolveAbsPath(rawCommon), resolveAbsPath(rawTop), true
}
