package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Scenario S14: wraps only the heavy call in-place while preserving cd, env assignments,
// and trailing light commands byte-for-byte.
func TestRewriteWrapsOnlyHeavyCallAndPreservesSurroundingShell(t *testing.T) {
	cmd := "cd apps/api && CI=1 npx jest && git status"
	res := Rewrite(cmd, RewriteOptions{Binary: "berth", Source: "claude"})
	if !res.Rewritten {
		t.Fatalf("expected command to be rewritten")
	}
	want := "cd apps/api && CI=1 berth run --class unit --source claude --as 'npx jest' -- npx jest && git status"
	if res.Command != want {
		t.Fatalf("got:\n  %s\nwant:\n  %s", res.Command, want)
	}
	if len(res.Classes) != 1 || res.Classes[0] != "unit" {
		t.Fatalf("Classes = %v, want [unit]", res.Classes)
	}
}

func TestRewritePreservesQuotesPipesRedirectionsAndHeredocs(t *testing.T) {
	t.Run("pipeline preserves downstream tee", func(t *testing.T) {
		cmd := `npx jest --maxWorkers=2 2>&1 | tee /tmp/out.log`
		res := Rewrite(cmd, RewriteOptions{Binary: "berth", Source: "claude"})
		if !res.Rewritten {
			t.Fatalf("expected rewrite")
		}
		if !strings.HasPrefix(res.Command, "berth run --class unit --source claude --as 'npx jest --maxWorkers=2' -- npx jest --maxWorkers=2 2>&1 | tee /tmp/out.log") {
			t.Fatalf("unexpected pipeline rewrite: %s", res.Command)
		}
	})

	t.Run("quoted heavy command inside echo is never rewritten", func(t *testing.T) {
		cmd := `echo "npx jest && cargo build && docker build ."`
		res := Rewrite(cmd, RewriteOptions{Binary: "berth", Source: "claude"})
		if res.Rewritten || res.Command != cmd {
			t.Fatalf("expected no rewrite for quoted string, got %q", res.Command)
		}
	})

	t.Run("heredoc body containing heavy commands is never rewritten", func(t *testing.T) {
		cmd := "cat <<'EOF' > notes.txt\nnpx jest\ndocker build .\nEOF\n"
		res := Rewrite(cmd, RewriteOptions{Binary: "berth", Source: "claude"})
		if res.Rewritten || res.Command != cmd {
			t.Fatalf("expected no rewrite for heredoc, got %q", res.Command)
		}
	})

	t.Run("sh -c running heavy command wraps outer shell call cleanly", func(t *testing.T) {
		cmd := `sh -c 'npm run build && echo done'`
		res := Rewrite(cmd, RewriteOptions{Binary: "berth", Source: "claude"})
		if !res.Rewritten {
			t.Fatalf("expected sh -c build to be rewritten")
		}
		if !strings.HasPrefix(res.Command, "berth run --class build --source claude") || !strings.HasSuffix(res.Command, " -- sh -c 'npm run build && echo done'") {
			t.Fatalf("unexpected sh -c rewrite: %s", res.Command)
		}
	})
}

func TestRewriteClassifiesHeavyAndLightCommandsAccurately(t *testing.T) {
	cases := []struct {
		name      string
		cmd       string
		wantHeavy bool
		wantClass string
	}{
		{"tsc build", "tsc --noEmit", true, "build"},
		{"nest build", "npx nest build", true, "build"},
		{"docker build", "docker build -t app:latest .", true, "build"},
		{"cargo build", "cargo build --release", true, "build"},
		{"go build", "go build ./...", true, "build"},
		{"next build", "npx next build", true, "build"},
		{"vite build", "pnpm exec vite build", true, "build"},
		{"gradle build", "./gradlew build", true, "build"},
		{"mvn package", "mvn package -DskipTests", true, "build"},
		{"jest integration config", "npx jest --config test/integration/jest.integration.config.ts foo.spec.ts", true, "integration"},
		{"vitest e2e", "npx vitest run tests/e2e/login.spec.ts", true, "integration"},
		{"pytest integration marker", "pytest -m integration tests/test_db.py", true, "integration"},
		{"jest full suite", "npx jest", true, "unit"},
		{"vitest full suite", "npx vitest run", true, "unit"},
		{"npm test", "npm test", true, "unit"},
		{"pnpm test", "pnpm test", true, "unit"},
		{"yarn test", "yarn test", true, "unit"},
		{"bun test", "bun test", true, "unit"},
		{"go test all", "go test ./...", true, "unit"},
		{"go test race", "go test -race ./internal/gate", true, "unit"},
		{"cargo test", "cargo test", true, "unit"},
		{"pytest full", "pytest", true, "unit"},
		{"playwright browser", "npx playwright test", true, "browser"},
		{"cypress browser", "npx cypress run", true, "browser"},

		// Light commands that must NOT be rewritten.
		{"single unit test file jest", "npx jest src/auth/login.spec.ts", false, ""},
		{"single unit test file vitest run", "npx vitest run src/auth/login.spec.ts", false, ""},
		{"two unit test files jest", "npx jest src/a.spec.ts src/b.test.ts", false, ""},
		{"turbo with leading flag", "turbo --force run build", true, "build"},
		{"shell builtin exec stays unwrapped", "exec npx jest", false, ""},
		{"shell builtin command stays unwrapped", "command npx jest", false, ""},
		{"single unit test file pytest", "pytest tests/test_parser.py", false, ""},
		{"single go test with -run", "go test ./internal/config -run TestDefaultBudget", false, ""},
		{"eslint", "npx eslint src/index.ts", false, ""},
		{"biome", "npx biome check .", false, ""},
		{"git status", "git status -sb", false, ""},
		{"pnpm install", "pnpm install --frozen-lockfile", false, ""},

		// Apple / Swift / Mobile
		{"xcodebuild build", "xcodebuild -workspace App.xcworkspace -scheme App build", true, "build"},
		{"xcodebuild archive", "xcodebuild -scheme App -archivePath build/App.xcarchive archive", true, "build"},
		{"xcodebuild test", "xcodebuild -scheme App -destination 'platform=iOS Simulator,name=iPhone 16' test", true, "unit"},
		{"swift build", "swift build -c release", true, "build"},
		{"swift test", "swift test --parallel", true, "unit"},
		{"flutter test", "flutter test", true, "unit"},
		{"flutter build", "flutter build ios --release", true, "build"},

		// C/C++ / Polyglot Build Systems
		{"cmake --build", "cmake --build build --parallel 8", true, "build"},
		{"ninja build", "ninja -C out/Release", true, "build"},
		{"bazel build", "bazel build //...", true, "build"},
		{"bazelisk build", "bazelisk --output_base /tmp/b build //cmd/app", true, "build"},
		{"bazel test", "bazel test //pkg/...", true, "unit"},
		{"bazelisk test", "bazelisk test //...", true, "unit"},
		{"buck2 build", "buck2 build //...", true, "build"},
		{"buck2 test", "buck2 test //...", true, "unit"},

		// Monorepo Orchestrators
		{"turbo run build", "turbo run build", true, "build"},
		{"turbo run test", "turbo run test", true, "unit"},
		{"turbo run check", "turbo run check", true, "unit"},
		{"turbo run typecheck", "turbo run typecheck", true, "build"},
		{"npx turbo build", "npx turbo build", true, "build"},
		{"pnpm turbo test", "pnpm turbo test", true, "unit"},
		{"bunx turbo run typecheck", "bunx turbo run typecheck", true, "build"},
		{"nx build", "nx build web", true, "build"},
		{"nx test", "nx test api", true, "unit"},
		{"nx run-many build", "nx run-many -t build", true, "build"},
		{"nx affected test", "nx affected -t test", true, "unit"},

		// Python / Ruby / PHP / Elixir / .NET
		{"uv run pytest", "uv run pytest", true, "unit"},
		{"uv run with extra pytest", "uv run --extra dev pytest", true, "unit"},
		{"poetry run pytest", "poetry run pytest", true, "unit"},
		{"pipenv run pytest", "pipenv run pytest", true, "unit"},
		{"python3 -m pytest", "python3 -m pytest", true, "unit"},
		{"bundle exec rspec", "bundle exec rspec", true, "unit"},
		{"rspec full", "rspec", true, "unit"},
		{"php artisan test", "php artisan test", true, "unit"},
		{"vendor/bin/pest", "vendor/bin/pest", true, "unit"},
		{"pest", "pest --parallel", true, "unit"},
		{"mix test", "mix test", true, "unit"},
		{"mix compile", "mix compile", true, "build"},
		{"dotnet build", "dotnet build MyApp.sln", true, "build"},
		{"dotnet test", "dotnet test", true, "unit"},

		// Containers
		{"podman build", "podman build -t app:dev .", true, "build"},
		{"podman-compose build", "podman-compose -f compose.yml build", true, "build"},
		{"docker compose build", "docker compose build", true, "build"},

		// Lightweight commands across ecosystems that MUST remain unrewritten
		{"swift --version", "swift --version", false, ""},
		{"xcodebuild -list", "xcodebuild -workspace App.xcworkspace -list", false, ""},
		{"cmake configure only", "cmake -S . -B build", false, ""},
		{"ninja dry-run", "ninja -n", false, ""},
		{"ninja tool query", "ninja -t targets", false, ""},
		{"bazel query", "bazel query //...", false, ""},
		{"buck2 targets", "buck2 targets //...", false, ""},
		{"docker ps", "docker ps", false, ""},
		{"podman ps", "podman ps", false, ""},
		{"podman-compose ps", "podman-compose ps", false, ""},
		{"uv pip list", "uv pip list", false, ""},
		{"flutter --version", "flutter --version", false, ""},
		{"dotnet --version", "dotnet --version", false, ""},
		{"php artisan route:list", "php artisan route:list", false, ""},
		{"nx run-many lint only", "nx run-many -t lint", false, ""},
		{"nx affected help", "nx affected --help", false, ""},
		{"nx run-many graph", "nx run-many --graph", false, ""},
		{"nx run project:target:config", "nx run web:build:production", true, "build"},
		{"nx run with leading flag", "nx run --skip-nx-cache api:test:ci", true, "unit"},
		{"turbo run lint with build filter", "turbo run --filter build lint", false, ""},
		{"turbo leading filter build lint", "turbo --filter build lint", false, ""},
		{"docker compose -p build ps", "docker compose -p build ps", false, ""},
		{"docker compose logs build", "docker compose logs build", false, ""},
		{"docker buildx inspect build", "docker buildx inspect build", false, ""},
		{"docker buildx build", "docker buildx build .", true, "build"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := Rewrite(tc.cmd, RewriteOptions{Binary: "berth", Source: "claude"})
			if res.Rewritten != tc.wantHeavy {
				t.Fatalf("Rewrite(%q).Rewritten = %v, want %v (out=%q)", tc.cmd, res.Rewritten, tc.wantHeavy, res.Command)
			}
			if tc.wantHeavy && (len(res.Classes) != 1 || res.Classes[0] != tc.wantClass) {
				t.Fatalf("Rewrite(%q).Classes = %v, want [%s]", tc.cmd, res.Classes, tc.wantClass)
			}
		})
	}
}

func TestRewriteGuardsSelfDisableAndParseErrors(t *testing.T) {
	cases := []struct {
		name       string
		cmd        string
		disableEnv bool
	}{
		{"already wrapped with berth", "berth run --class unit -- npx jest", false},
		{"already wrapped with full path berth", "'/usr/local/bin/berth' exec -- npm test", false},
		{"already wrapped with heavy-run", "~/.claude/skills/heavy-run/scripts/heavy-run exec --class unit -- npx jest", false},
		{"inline BERTH_DISABLE=1", "BERTH_DISABLE=1 npx jest", false},
		{"export BERTH_DISABLE=1", "export BERTH_DISABLE=1 && npx jest", false},
		{"env BERTH_DISABLE=1", "env BERTH_DISABLE=1 npx jest", false},
		{"process env BERTH_DISABLE=1", "npx jest", true},
		{"unclosed quote parse error fails open", "npx jest 'unclosed", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := Rewrite(tc.cmd, RewriteOptions{
				Binary:     "berth",
				Source:     "claude",
				DisableEnv: tc.disableEnv,
			})
			if res.Rewritten || res.Command != tc.cmd {
				t.Fatalf("expected untouched pass-through for %q, got rewritten=%v cmd=%q", tc.cmd, res.Rewritten, res.Command)
			}
		})
	}
}

func TestRewriteTracksCdAndExpandsPackageJSONScriptsUpToThreeLevels(t *testing.T) {
	root := t.TempDir()
	apiDir := filepath.Join(root, "apps", "api")
	if err := os.MkdirAll(apiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pkg := `{
  "scripts": {
    "check": "pnpm run typecheck && pnpm run test:ci",
    "typecheck": "tsc --noEmit",
    "test:ci": "jest --maxWorkers=2",
    "lint": "eslint src/",
    "loopA": "pnpm run loopB",
    "loopB": "pnpm run loopA"
  }
}`
	if err := os.WriteFile(filepath.Join(apiDir, "package.json"), []byte(pkg), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("cd into subdirectory expands nested package.json script", func(t *testing.T) {
		cmd := "cd apps/api && pnpm run check && git status"
		res := Rewrite(cmd, RewriteOptions{Binary: "berth", Source: "claude", Cwd: root})
		if !res.Rewritten {
			t.Fatalf("expected rewrite for pnpm run check")
		}
		if len(res.Classes) != 1 || res.Classes[0] != "build" {
			t.Fatalf("Classes = %v, want [build] (heaviest of tsc + jest)", res.Classes)
		}
		want := "cd apps/api && berth run --class build --source claude --as 'pnpm run check' -- pnpm run check && git status"
		if res.Command != want {
			t.Fatalf("got:\n  %s\nwant:\n  %s", res.Command, want)
		}
	})

	t.Run("pnpm -C relative subdir resolves package.json once", func(t *testing.T) {
		cmd := "pnpm -C apps/api run check"
		res := Rewrite(cmd, RewriteOptions{Binary: "berth", Source: "claude", Cwd: root})
		if !res.Rewritten || len(res.Classes) != 1 || res.Classes[0] != "build" {
			t.Fatalf("expected build rewrite for pnpm -C apps/api run check, got %+v", res)
		}
	})

	t.Run("light script lint stays untouched", func(t *testing.T) {
		cmd := "cd apps/api && pnpm run lint"
		res := Rewrite(cmd, RewriteOptions{Binary: "berth", Source: "claude", Cwd: root})
		if res.Rewritten {
			t.Fatalf("expected lint script not to be rewritten, got %q", res.Command)
		}
	})

	t.Run("cyclic package.json scripts terminate safely without rewriting", func(t *testing.T) {
		cmd := "cd apps/api && pnpm run loopA"
		res := Rewrite(cmd, RewriteOptions{Binary: "berth", Source: "claude", Cwd: root})
		if res.Rewritten {
			t.Fatalf("expected cyclic script not to rewrite, got %q", res.Command)
		}
	})
}

func TestRewriteRespectsRepoLocalBerthJSON(t *testing.T) {
	root := t.TempDir()
	orcaDir := filepath.Join(root, ".orca")
	if err := os.MkdirAll(orcaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rules := `{
  "heavy": {
    "build": ["my-custom-compiler"],
    "unit": ["my-runner"]
  },
  "light": ["tsc --noEmit"]
}`
	if err := os.WriteFile(filepath.Join(orcaDir, "berth.json"), []byte(rules), 0o644); err != nil {
		t.Fatal(err)
	}

	resHeavy := Rewrite("my-custom-compiler --all", RewriteOptions{Binary: "berth", Source: "claude", Cwd: root})
	if !resHeavy.Rewritten || len(resHeavy.Classes) != 1 || resHeavy.Classes[0] != "build" {
		t.Fatalf("expected custom heavy build rewrite, got %+v", resHeavy)
	}

	resLight := Rewrite("tsc --noEmit", RewriteOptions{Binary: "berth", Source: "claude", Cwd: root})
	if resLight.Rewritten {
		t.Fatalf("expected .orca/berth.json light override to skip tsc --noEmit, got %q", resLight.Command)
	}
}

func TestHandleClaudeSplitsTimeoutAndWrapsBashOnly(t *testing.T) {
	in := `{
  "tool_name": "Bash",
  "tool_input": {
    "command": "cd apps/api && CI=1 npx jest && git status",
    "timeout": 120000,
    "description": "Run unit tests"
  },
  "cwd": "/tmp"
}`
	outBytes, err := HandleClaude([]byte(in), AdapterOptions{Binary: "berth"})
	if err != nil {
		t.Fatalf("HandleClaude error: %v", err)
	}
	if len(outBytes) == 0 {
		t.Fatalf("expected rewritten output")
	}
	if strings.Contains(string(outBytes), `\u0026`) {
		t.Fatalf("hook output should not HTML-escape &&: %s", string(outBytes))
	}

	var parsed struct {
		HookSpecificOutput struct {
			HookEventName string         `json:"hookEventName"`
			UpdatedInput  map[string]any `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(outBytes, &parsed); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if parsed.HookSpecificOutput.HookEventName != "PreToolUse" {
		t.Fatalf("hookEventName = %q, want PreToolUse", parsed.HookSpecificOutput.HookEventName)
	}
	if gotTimeout := int(parsed.HookSpecificOutput.UpdatedInput["timeout"].(float64)); gotTimeout != 600000 {
		t.Fatalf("updated timeout = %d, want 600000", gotTimeout)
	}
	if parsed.HookSpecificOutput.UpdatedInput["description"] != "Run unit tests" {
		t.Fatalf("expected description preserved, got %v", parsed.HookSpecificOutput.UpdatedInput["description"])
	}
	cmdStr := parsed.HookSpecificOutput.UpdatedInput["command"].(string)
	if !strings.Contains(cmdStr, "--wait 480s") || !strings.Contains(cmdStr, "--timeout 120s") {
		t.Fatalf("expected split --wait 480s and --timeout 120s in %q", cmdStr)
	}

	// Pass-through for non-Bash or light command returns empty output.
	passBytes, err := HandleClaude([]byte(`{"tool_name":"Bash","tool_input":{"command":"git status"}}`), AdapterOptions{Binary: "berth"})
	if err != nil || len(passBytes) != 0 {
		t.Fatalf("expected empty pass-through for light command, got %q err=%v", string(passBytes), err)
	}
	readToolBytes, err := HandleClaude([]byte(`{"tool_name":"Read","tool_input":{"file_path":"a.go"}}`), AdapterOptions{Binary: "berth"})
	if err != nil || len(readToolBytes) != 0 {
		t.Fatalf("expected empty pass-through for Read tool, got %q err=%v", string(readToolBytes), err)
	}
}

func TestHandleCodexRewritesOnlyInBypassPermissionsMode(t *testing.T) {
	defaultMode := `{"tool_name":"Bash","permission_mode":"default","tool_input":{"command":"npm test"},"cwd":"/tmp"}`
	if out, err := HandleCodex([]byte(defaultMode), AdapterOptions{Binary: "berth"}); err != nil || len(out) != 0 {
		t.Fatalf("expected no rewrite outside bypassPermissions, got %q err=%v", string(out), err)
	}

	bypassMode := `{"tool_name":"Bash","permission_mode":"bypassPermissions","tool_input":{"command":"npm test"},"cwd":"/tmp"}`
	out, err := HandleCodex([]byte(bypassMode), AdapterOptions{Binary: "berth"})
	if err != nil || len(out) == 0 {
		t.Fatalf("expected rewrite in bypassPermissions, got %q err=%v", string(out), err)
	}
	var parsed struct {
		HookSpecificOutput struct {
			HookEventName      string         `json:"hookEventName"`
			PermissionDecision string         `json:"permissionDecision"`
			UpdatedInput       map[string]any `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal codex output: %v", err)
	}
	if parsed.HookSpecificOutput.PermissionDecision != "allow" {
		t.Fatalf("permissionDecision = %q, want allow", parsed.HookSpecificOutput.PermissionDecision)
	}
	if !strings.Contains(parsed.HookSpecificOutput.UpdatedInput["command"].(string), "berth run --class unit --source codex") {
		t.Fatalf("unexpected codex command: %v", parsed.HookSpecificOutput.UpdatedInput["command"])
	}
}

func TestHandleAgyEmitsAskOverwriteForHeavyAndEmptyStdoutForLight(t *testing.T) {
	heavyIn := `{
  "conversationId": "conv-123",
  "cwd": "/tmp",
  "toolCall": {
    "id": "call-1",
    "name": "run_command",
    "args": {
      "CommandLine": "cd apps/api && CI=1 npx jest && git status"
    }
  }
}`
	out, err := HandleAgy([]byte(heavyIn), AdapterOptions{Binary: "berth"})
	if err != nil {
		t.Fatalf("HandleAgy error: %v", err)
	}
	var parsed struct {
		Decision  string            `json:"decision"`
		Overwrite map[string]string `json:"overwrite"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal agy output: %v (raw=%s)", err, string(out))
	}
	if parsed.Decision != "ask" {
		t.Fatalf("decision = %q, want ask", parsed.Decision)
	}
	wantCmd := "cd apps/api && CI=1 berth run --class unit --source agy --as 'npx jest' -- npx jest && git status"
	if parsed.Overwrite["CommandLine"] != wantCmd {
		t.Fatalf("overwrite.CommandLine =\n  %s\nwant:\n  %s", parsed.Overwrite["CommandLine"], wantCmd)
	}

	lightIn := `{"cwd":"/tmp","toolCall":{"name":"run_command","args":{"CommandLine":"git status"}}}`
	passOut, err := HandleAgy([]byte(lightIn), AdapterOptions{Binary: "berth"})
	if err != nil || len(passOut) != 0 {
		t.Fatalf("expected completely empty stdout on agy pass-through, got %q err=%v", string(passOut), err)
	}
}

func TestHandleOrcaMatchesSharedContractAndAvoidsDoubleWrapping(t *testing.T) {
	in := `{"agent":"claude","workspaceId":"ws-1","terminalId":"term-1","tool":"Bash","input":{"command":"cargo build --release","timeout":120000}}`
	out, err := HandleOrca([]byte(in), AdapterOptions{Binary: "berth"})
	if err != nil {
		t.Fatalf("HandleOrca error: %v", err)
	}
	var parsed struct {
		Rewritten bool           `json:"rewritten"`
		Input     map[string]any `json:"input"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal orca output: %v", err)
	}
	if !parsed.Rewritten {
		t.Fatalf("expected rewritten=true")
	}
	if int(parsed.Input["timeout"].(float64)) != 600000 {
		t.Fatalf("timeout = %v, want 600000", parsed.Input["timeout"])
	}
	rewrittenCmd := parsed.Input["command"].(string)
	if !strings.Contains(rewrittenCmd, "berth run --class build --source claude") {
		t.Fatalf("unexpected rewritten command: %s", rewrittenCmd)
	}

	// Passing the Orca-rewritten command through Claude's CLI PreToolUse hook must be a no-op (no double wrapping).
	claudePayload, _ := json.Marshal(map[string]any{
		"tool_name":  "Bash",
		"tool_input": parsed.Input,
		"cwd":        "/tmp",
	})
	secondOut, err := HandleClaude(claudePayload, AdapterOptions{Binary: "berth"})
	if err != nil || len(secondOut) != 0 {
		t.Fatalf("expected no-op when Claude CLI hook sees Orca-rewritten command, got %q err=%v", string(secondOut), err)
	}

	// Light command returns exact {"rewritten":false}.
	lightOut, err := HandleOrca([]byte(`{"agent":"claude","tool":"Bash","input":{"command":"git diff"}}`), AdapterOptions{Binary: "berth"})
	if err != nil {
		t.Fatalf("HandleOrca light error: %v", err)
	}
	if string(lightOut) != `{"rewritten":false}` {
		t.Fatalf("light orca output = %s, want {\"rewritten\":false}", string(lightOut))
	}
}

func TestSplitToolTimeoutEdgeCases(t *testing.T) {
	newMs, cmdT, waitT := splitToolTimeout(0)
	if newMs != 600000 || cmdT != 120*time.Second || waitT != 480*time.Second {
		t.Fatalf("default split = (%d, %v, %v)", newMs, cmdT, waitT)
	}
	newMs, cmdT, waitT = splitToolTimeout(300000)
	if newMs != 600000 || cmdT != 300*time.Second || waitT != 300*time.Second {
		t.Fatalf("300s split = (%d, %v, %v)", newMs, cmdT, waitT)
	}
	newMs, cmdT, waitT = splitToolTimeout(600000)
	if newMs != 600000 || cmdT != 600*time.Second || waitT != 595*time.Second {
		t.Fatalf("600s split = (%d, %v, %v), want (600000, 10m0s, 9m55s)", newMs, cmdT, waitT)
	}
	newMs, cmdT, waitT = splitToolTimeout(900000)
	if newMs != 900000 || cmdT != 900*time.Second || waitT != 895*time.Second {
		t.Fatalf("900s split = (%d, %v, %v), want (900000, 15m0s, 14m55s)", newMs, cmdT, waitT)
	}
}

func TestHandleClaudeBoundsWaitBelowToolTimeoutWhenCallerPassesMaxTimeout(t *testing.T) {
	in := `{
  "tool_name": "Bash",
  "tool_input": {
    "command": "go test -race ./...",
    "timeout": 600000
  },
  "cwd": "/tmp"
}`
	outBytes, err := HandleClaude([]byte(in), AdapterOptions{Binary: "berth"})
	if err != nil {
		t.Fatalf("HandleClaude error: %v", err)
	}
	var parsed struct {
		HookSpecificOutput struct {
			UpdatedInput map[string]any `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(outBytes, &parsed); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if gotTimeout := int(parsed.HookSpecificOutput.UpdatedInput["timeout"].(float64)); gotTimeout != 600000 {
		t.Fatalf("updated timeout = %d, want 600000", gotTimeout)
	}
	cmdStr := parsed.HookSpecificOutput.UpdatedInput["command"].(string)
	if !strings.Contains(cmdStr, "--wait 595s") || !strings.Contains(cmdStr, "--timeout 600s") {
		t.Fatalf("expected explicit --wait 595s and --timeout 600s when caller passes 600000ms, got %q", cmdStr)
	}
}

func TestResolveHookBinaryUsesExecutableWhenPathPointsElsewhere(t *testing.T) {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		t.Fatalf("os.Executable: %v", err)
	}

	t.Run("returns bare berth when PATH resolves to the running executable", func(t *testing.T) {
		binDir := t.TempDir()
		linkPath := filepath.Join(binDir, "berth")
		if err := os.Symlink(exe, linkPath); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		t.Setenv("PATH", binDir)
		if got := ResolveHookBinary(); got != "berth" {
			t.Fatalf("ResolveHookBinary() = %q, want %q", got, "berth")
		}
	})

	t.Run("returns full executable path when PATH points to a different berth binary", func(t *testing.T) {
		binDir := t.TempDir()
		otherPath := filepath.Join(binDir, "berth")
		if err := os.WriteFile(otherPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("write dummy berth: %v", err)
		}
		t.Setenv("PATH", binDir)
		if got := ResolveHookBinary(); got != exe {
			t.Fatalf("ResolveHookBinary() = %q, want running executable %q", got, exe)
		}
	})
}

func TestRewriteNeverModifiesBerthQueueCommands(t *testing.T) {
	cases := []string{
		`berth queue bump 4`,
		`berth queue promote --id 4 --json`,
		`berth queue force --label "npm run build"`,
		`berth queue run "pytest -q"`,
		`env BERTH_HOME=/tmp/x berth queue force 9`,
		`/usr/local/bin/berth queue bump "go test ./..."`,
	}
	for _, cmd := range cases {
		res := Rewrite(cmd, RewriteOptions{Source: "claude", Cwd: t.TempDir()})
		if res.Rewritten || res.Command != cmd {
			t.Errorf("Rewrite(%q) = (rewritten=%v, %q), want unchanged", cmd, res.Rewritten, res.Command)
		}
	}
}
