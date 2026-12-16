package jobkey_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xrchitron/berth/internal/jobkey"
)

// Scenario S11 (AC-2): Two linked git worktrees of the same repository must produce
// the exact same learning key for the same relative directory and command.
func TestBuildSharesLearningKeyAcrossGitWorktrees(t *testing.T) {
	root := t.TempDir()
	mainRepo := filepath.Join(root, "repo")
	wtB := filepath.Join(root, "wt-b")

	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}

	if err := os.MkdirAll(filepath.Join(mainRepo, "apps", "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(mainRepo, "init")
	if err := os.WriteFile(filepath.Join(mainRepo, "apps", "api", "index.ts"), []byte("export {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(mainRepo, "add", ".")
	runGit(mainRepo, "commit", "-m", "init")
	runGit(mainRepo, "worktree", "add", wtB, "-b", "feat-b")

	keyA, normA := jobkey.Build(filepath.Join(mainRepo, "apps", "api"), "", []string{"npx", "jest"})
	keyB, normB := jobkey.Build(filepath.Join(wtB, "apps", "api"), "", []string{"npx", "jest"})

	if !strings.HasPrefix(keyA, "git:") {
		t.Fatalf("expected git: prefix, got %q", keyA)
	}
	if keyA != keyB {
		t.Fatalf("worktrees produced different keys:\nA: %q\nB: %q", keyA, keyB)
	}
	if normA != "npx jest" || normB != "npx jest" {
		t.Fatalf("unexpected normalized labels: %q / %q", normA, normB)
	}
}

func TestNormalizeStripsLineNumbersAndTempPaths(t *testing.T) {
	got := jobkey.NormalizeLabel("npx jest src/foo.spec.ts:142 /tmp/run-9823/cfg.json")
	want := "npx jest src/foo.spec.ts <tmp>"
	if got != want {
		t.Fatalf("NormalizeLabel() = %q, want %q", got, want)
	}
}

func TestBuildFallsBackToDirPrefixOutsideGit(t *testing.T) {
	dir := t.TempDir()
	key, label := jobkey.Build(dir, "pnpm build", []string{"pnpm", "run", "build"})
	if !strings.HasPrefix(key, "dir:") {
		t.Fatalf("expected dir: prefix, got %q", key)
	}
	if label != "pnpm build" {
		t.Fatalf("label = %q, want pnpm build", label)
	}
}
