package hook

import (
	"path/filepath"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/xrchitron/berth/internal/config"
)

// isSelfCommand returns true when the executable basename is berth or heavy-run.
func isSelfCommand(cmd string) bool {
	if cmd == "" {
		return false
	}
	base := filepath.Base(cmd)
	return base == "berth" || base == "heavy-run"
}

var lightCommands = map[string]bool{
	"eslint":     true,
	"biome":      true,
	"prettier":   true,
	"oxlint":     true,
	"stylelint":  true,
	"rubocop":    true,
	"flake8":     true,
	"ruff":       true,
	"black":      true,
	"isort":      true,
	"gofmt":      true,
	"git":        true,
	"gh":         true,
	"glab":       true,
	"ls":         true,
	"cat":        true,
	"head":       true,
	"tail":       true,
	"echo":       true,
	"printf":     true,
	"pwd":        true,
	"cd":         true,
	"rg":         true,
	"grep":       true,
	"find":       true,
	"fd":         true,
	"jq":         true,
	"curl":       true,
	"mkdir":      true,
	"rm":         true,
	"cp":         true,
	"mv":         true,
	"touch":      true,
	"chmod":      true,
	"wc":         true,
	"sort":       true,
	"uniq":       true,
	"tr":         true,
	"sed":        true,
	"awk":        true,
	"cut":        true,
	"xargs":      true,
	"tee":        true,
	"which":      true,
	"type":       true,
	"stat":       true,
	"date":       true,
	"sleep":      true,
	"true":       true,
	"false":      true,
	"test":       true,
	"[":          true,
	"export":     true,
	"unset":      true,
	"set":        true,
	"source":     true,
	".":          true,
	"ssh":        true,
	"scp":        true,
	"ps":         true,
	"kill":       true,
	"pkill":      true,
	"lsof":       true,
}

var lightPackageManagerSubcommands = map[string]bool{
	"install":  true,
	"i":        true,
	"ci":       true,
	"add":      true,
	"remove":   true,
	"rm":       true,
	"uninstall": true,
	"ls":       true,
	"list":     true,
	"why":      true,
	"info":     true,
	"view":     true,
	"outdated": true,
	"config":   true,
	"publish":  true,
	"pack":     true,
	"login":    true,
	"logout":   true,
	"whoami":   true,
	"version":  true,
	"audit":    true,
	"prune":    true,
	"store":    true,
	"cache":    true,
	"init":     true,
	"create":   true,
	"link":     true,
	"unlink":   true,
	"dedupe":   true,
	"update":   true,
	"up":       true,
	"upgrade":  true,
	"help":     true,
}

// classifyArgv determines whether a simple command invocation is heavy and infers its --class.
func classifyArgv(argv []string, cwd string, cache *resolverCache, depth int, visited map[string]bool) (string, bool) {
	if len(argv) == 0 || depth > maxScriptExpandDepth {
		return "", false
	}
	if isSelfCommand(argv[0]) {
		return "", false
	}

	// Check repo-local .orca/berth.json overrides against the original argv first.
	if rules := cache.findRepoRules(cwd); rules != nil {
		if class, heavy, matched := matchRepoRules(rules, argv); matched {
			return class, heavy
		}
	}

	// Unwrap transparent wrappers (env, cross-env, npx, pnpm exec, uv run, etc.).
	unwrapped, effCwd := unwrapCommand(argv, cwd)
	if len(unwrapped) == 0 || isSelfCommand(unwrapped[0]) {
		return "", false
	}

	// Also check repo-local rules against the unwrapped command.
	if len(unwrapped) != len(argv) || effCwd != cwd {
		if rules := cache.findRepoRules(effCwd); rules != nil {
			if class, heavy, matched := matchRepoRules(rules, unwrapped); matched {
				return class, heavy
			}
		}
	}

	base := filepath.Base(unwrapped[0])
	args := unwrapped[1:]

	if lightCommands[base] {
		return "", false
	}

	// Handle `sh -c '...'`, `bash -lc "..."`, `zsh -c '...'`.
	if base == "sh" || base == "bash" || base == "zsh" || base == "dash" {
		if script, ok := extractShellDashC(args); ok {
			return classifyShellScript(script, effCwd, cache, depth+1, visited)
		}
		return "", false
	}

	// Handle package managers (npm, pnpm, yarn, bun).
	if base == "npm" || base == "pnpm" || base == "yarn" || base == "bun" {
		return classifyPackageManager(base, args, effCwd, cache, depth, visited)
	}

	// Direct tool classification.
	switch base {
	case "tsc", "vue-tsc":
		return "build", true
	case "webpack", "rspack", "rollup":
		return "build", true
	case "nest":
		if sub := firstNonFlag(args); sub == "build" {
			return "build", true
		}
		return "", false
	case "next", "vite", "nuxt", "astro", "parcel", "esbuild":
		if sub := firstNonFlag(args); sub == "build" {
			return "build", true
		}
		return "", false
	case "turbo":
		return classifyTurbo(args)
	case "nx":
		return classifyNx(args)
	case "docker", "podman":
		return classifyDocker(args)
	case "docker-compose", "podman-compose":
		return classifyComposeCLI(args)
	case "xcodebuild":
		return classifyXcodebuild(args)
	case "swift":
		return classifySwift(args)
	case "flutter":
		return classifyFlutter(args)
	case "cmake":
		return classifyCmake(args)
	case "ninja":
		return classifyNinja(args)
	case "bazel", "bazelisk":
		return classifyBazel(args)
	case "buck2":
		return classifyBuck2(args)
	case "cargo":
		sub := firstNonFlag(args)
		switch sub {
		case "build", "b":
			return "build", true
		case "test", "t":
			return "unit", true
		}
		return "", false
	case "go":
		sub := firstNonFlag(args)
		switch sub {
		case "build":
			return "build", true
		case "test":
			return classifyGoTest(args)
		}
		return "", false
	case "gradle", "gradlew":
		return classifyGradle(args)
	case "mvn", "mvnw":
		return classifyMaven(args)
	case "dotnet":
		return classifyDotnet(args)
	case "mix":
		return classifyMix(args)
	case "php":
		return classifyPHP(args)
	case "python", "python3":
		return classifyPython(args)
	case "playwright", "cypress":
		return "browser", true
	case "vitest":
		vArgs := args
		if len(vArgs) > 0 && (vArgs[0] == "run" || vArgs[0] == "related") {
			vArgs = vArgs[1:]
		}
		return classifyTestArgs(vArgs, false)
	case "jest", "pytest", "py.test", "mocha", "rspec", "pest", "phpunit":
		return classifyTestArgs(args, false)
	}

	return "", false
}

// unwrapCommand strips transparent runner prefixes (env, npx, pnpm exec, uv run, etc.)
// and updates cwd when a directory flag like -C / --prefix / --cwd is given.
func unwrapCommand(argv []string, cwd string) ([]string, string) {
	cur := argv
	effCwd := cwd

	for len(cur) > 0 {
		base := filepath.Base(cur[0])
		switch base {
		case "env", "cross-env":
			i := 1
			for i < len(cur) {
				tok := cur[i]
				if tok == "--" {
					i++
					break
				}
				if base == "env" && (tok == "-u" || tok == "-C" || tok == "-S") {
					if tok == "-C" && i+1 < len(cur) {
						effCwd = resolveCwd(effCwd, cur[i+1])
					}
					i += 2
					continue
				}
				if strings.HasPrefix(tok, "-") || isEnvAssignToken(tok) {
					i++
					continue
				}
				break
			}
			if i >= len(cur) {
				return nil, effCwd
			}
			cur = cur[i:]

		case "nohup":
			i := 1
			for i < len(cur) && strings.HasPrefix(cur[i], "-") {
				if cur[i] == "--" {
					i++
					break
				}
				i++
			}
			if i >= len(cur) {
				return nil, effCwd
			}
			cur = cur[i:]

		case "nice":
			i := 1
			for i < len(cur) && strings.HasPrefix(cur[i], "-") {
				if cur[i] == "-n" {
					i += 2
					continue
				}
				i++
			}
			if i >= len(cur) {
				return nil, effCwd
			}
			cur = cur[i:]

		case "timeout":
			i := 1
			for i < len(cur) && strings.HasPrefix(cur[i], "-") {
				if cur[i] == "-k" || cur[i] == "-s" || cur[i] == "--signal" || cur[i] == "--kill-after" {
					i += 2
					continue
				}
				i++
			}
			// Skip the duration argument.
			if i < len(cur) {
				i++
			}
			if i >= len(cur) {
				return nil, effCwd
			}
			cur = cur[i:]

		case "npx", "pnpx", "bunx":
			i := 1
			for i < len(cur) {
				tok := cur[i]
				if tok == "--" {
					i++
					break
				}
				if tok == "-p" || tok == "--package" || tok == "-c" || tok == "--call" {
					i += 2
					continue
				}
				if strings.HasPrefix(tok, "-") {
					i++
					continue
				}
				break
			}
			if i >= len(cur) {
				return nil, effCwd
			}
			cur = cur[i:]

		case "uv", "poetry", "pipenv":
			if len(cur) >= 3 && cur[1] == "run" {
				i := 2
				for i < len(cur) && strings.HasPrefix(cur[i], "-") {
					tok := cur[i]
					if tok == "--" {
						i++
						break
					}
					if isPythonRunnerValueFlag(base, tok) && i+1 < len(cur) {
						i += 2
						continue
					}
					i++
				}
				if i < len(cur) {
					cur = cur[i:]
					continue
				}
			}
			return cur, effCwd

		case "bundle":
			if len(cur) >= 3 && cur[1] == "exec" {
				cur = cur[2:]
				continue
			}
			return cur, effCwd

		case "pnpm", "yarn", "npm", "bun":
			subIdx, newCwd := scanPMLeadingFlags(base, cur[1:], effCwd)
			if subIdx < len(cur)-1 {
				sub := cur[1+subIdx]
				if sub == "exec" || sub == "dlx" {
					next := cur[2+subIdx:]
					if len(next) > 0 && next[0] == "--" {
						next = next[1:]
					}
					if len(next) > 0 {
						effCwd = newCwd
						cur = next
						continue
					}
				}
			}
			return cur, effCwd

		default:
			return cur, effCwd
		}
	}
	return cur, effCwd
}

func scanPMLeadingFlags(pm string, args []string, cwd string) (int, string) {
	effCwd := cwd
	i := 0
	for i < len(args) {
		tok := args[i]
		if tok == "--" {
			return i + 1, effCwd
		}
		if !strings.HasPrefix(tok, "-") {
			return i, effCwd
		}
		switch {
		case tok == "-C" || tok == "--dir" || tok == "--prefix" || tok == "--cwd":
			if i+1 < len(args) {
				effCwd = resolveCwd(effCwd, args[i+1])
				i += 2
				continue
			}
		case strings.HasPrefix(tok, "--dir="):
			effCwd = resolveCwd(effCwd, strings.TrimPrefix(tok, "--dir="))
		case strings.HasPrefix(tok, "--prefix="):
			effCwd = resolveCwd(effCwd, strings.TrimPrefix(tok, "--prefix="))
		case strings.HasPrefix(tok, "--cwd="):
			effCwd = resolveCwd(effCwd, strings.TrimPrefix(tok, "--cwd="))
		case tok == "-F" || tok == "--filter" || tok == "-w" || tok == "--workspace":
			if tok != "-w" && i+1 < len(args) {
				i += 2
				continue
			}
		}
		i++
	}
	return i, effCwd
}

func classifyPackageManager(pm string, args []string, cwd string, cache *resolverCache, depth int, visited map[string]bool) (string, bool) {
	subIdx, effCwd := scanPMLeadingFlags(pm, args, cwd)
	if subIdx >= len(args) {
		return "", false
	}
	sub := args[subIdx]
	rest := args[subIdx+1:]

	if lightPackageManagerSubcommands[sub] {
		return "", false
	}

	scripts := cache.findPackageScripts(effCwd)

	switch sub {
	case "run", "run-script":
		if len(rest) == 0 {
			return "", false
		}
		scriptName := rest[0]
		extraArgs := stripLeadingDoubleDash(rest[1:])
		if scripts != nil {
			if body, ok := scripts[scriptName]; ok {
				return classifyPackageScript(scriptName, body, extraArgs, effCwd, cache, depth, visited)
			}
		}
		return classifyScriptNameHeuristic(scriptName, extraArgs)

	case "test", "t":
		extraArgs := stripLeadingDoubleDash(rest)
		if scripts != nil {
			if body, ok := scripts["test"]; ok {
				return classifyPackageScript("test", body, extraArgs, effCwd, cache, depth, visited)
			}
		}
		return classifyTestArgs(extraArgs, false)

	case "build":
		extraArgs := stripLeadingDoubleDash(rest)
		if scripts != nil {
			if body, ok := scripts["build"]; ok {
				return classifyPackageScript("build", body, extraArgs, effCwd, cache, depth, visited)
			}
		}
		return "build", true

	default:
		// pnpm / yarn / bun allow running package.json scripts directly without `run`.
		if pm == "pnpm" || pm == "yarn" || pm == "bun" {
			extraArgs := stripLeadingDoubleDash(rest)
			if scripts != nil {
				if body, ok := scripts[sub]; ok {
					return classifyPackageScript(sub, body, extraArgs, effCwd, cache, depth, visited)
				}
			}
			switch sub {
			case "vitest", "jest", "playwright", "cypress", "tsc", "turbo", "nx", "vite", "next", "nest", "webpack", "rspack":
				return classifyArgv(append([]string{sub}, extraArgs...), effCwd, cache, depth+1, visited)
			}
		}
	}
	return "", false
}

func classifyPackageScript(name, body string, extraArgs []string, cwd string, cache *resolverCache, depth int, visited map[string]bool) (string, bool) {
	if depth >= maxScriptExpandDepth {
		return classifyScriptNameHeuristic(name, extraArgs)
	}
	visitKey := cwd + "\x00" + name
	if visited[visitKey] {
		return "", false
	}
	nextVisited := make(map[string]bool, len(visited)+1)
	for k, v := range visited {
		nextVisited[k] = v
	}
	nextVisited[visitKey] = true

	// If extra args were passed (e.g. `pnpm test -- foo.spec.ts`), append them to a simple single-call body
	// so scoped single-file detection works accurately.
	fullScript := body
	if len(extraArgs) > 0 && !strings.ContainsAny(body, ";&|") {
		quoted := make([]string, len(extraArgs))
		for i, a := range extraArgs {
			quoted[i] = shellQuote(a)
		}
		fullScript = body + " " + strings.Join(quoted, " ")
	}

	if class, heavy := classifyShellScript(fullScript, cwd, cache, depth+1, nextVisited); heavy {
		// If the script name explicitly signals integration/e2e and the body resolved to unit, upgrade to integration.
		if class == "unit" && containsIntegrationMarker(name) {
			return "integration", true
		}
		return class, true
	}
	return "", false
}

func classifyShellScript(script string, cwd string, cache *resolverCache, depth int, visited map[string]bool) (string, bool) {
	if depth > maxScriptExpandDepth || strings.TrimSpace(script) == "" {
		return "", false
	}
	parser := syntax.NewParser(syntax.Variant(syntax.LangBash))
	file, err := parser.Parse(strings.NewReader(script), "")
	if err != nil {
		return "", false
	}
	if astHasSelfOrDisable(file) {
		return "", false
	}

	bestClass := ""
	bestWeight := 0
	walkScriptCalls(file, cwd, func(call *syntax.CallExpr, curCwd string) {
		argv := callExprArgv(call)
		if len(argv) == 0 {
			return
		}
		class, heavy := classifyArgv(argv, curCwd, cache, depth, visited)
		if !heavy {
			return
		}
		if w, ok := config.ClassWeightMB(class); ok && w > bestWeight {
			bestClass = class
			bestWeight = w
		}
	})
	return bestClass, bestClass != ""
}

func classifyScriptNameHeuristic(scriptName string, extraArgs []string) (string, bool) {
	lower := strings.ToLower(scriptName)
	switch {
	case strings.Contains(lower, "lint") || strings.Contains(lower, "format") || strings.Contains(lower, "fmt"):
		return "", false
	case strings.Contains(lower, "playwright") || strings.Contains(lower, "cypress"):
		return "browser", true
	case containsIntegrationMarker(lower):
		return "integration", true
	case lower == "build" || strings.HasPrefix(lower, "build:") || strings.HasSuffix(lower, ":build") || lower == "compile" || lower == "typecheck" || lower == "type-check" || strings.HasPrefix(lower, "typecheck:"):
		return "build", true
	case lower == "check" || strings.HasPrefix(lower, "check:"):
		return "unit", true
	case lower == "test" || strings.HasPrefix(lower, "test:") || strings.HasSuffix(lower, ":test"):
		return classifyTestArgs(extraArgs, false)
	}
	return "", false
}

func isPythonRunnerValueFlag(runner, tok string) bool {
	switch runner {
	case "uv":
		switch tok {
		case "-p", "--python", "--with", "--with-editable", "--with-requirements",
			"--extra", "--group", "--directory", "--project", "--package", "--env-file", "-C":
			return true
		}
	case "poetry":
		switch tok {
		case "-C", "--directory", "-P", "--project":
			return true
		}
	}
	return false
}

func isTurboValueFlag(tok string) bool {
	switch tok {
	case "-F", "--filter", "--concurrency", "--env-mode", "--output-logs", "--cache-dir", "--cwd", "--token", "--team":
		return true
	}
	return false
}

func firstTurboTokenWithIndex(args []string) (string, int) {
	skipNext := false
	for i, tok := range args {
		if skipNext {
			skipNext = false
			continue
		}
		if tok == "--" {
			return "", -1
		}
		if isTurboValueFlag(tok) {
			skipNext = true
			continue
		}
		if strings.HasPrefix(tok, "-") {
			continue
		}
		return tok, i
	}
	return "", -1
}

func classifyTurbo(args []string) (string, bool) {
	sub, subIdx := firstTurboTokenWithIndex(args)
	if subIdx < 0 {
		return "", false
	}
	rest := args[subIdx+1:]
	switch sub {
	case "build", "typecheck", "type-check":
		return "build", true
	case "check":
		return "unit", true
	case "test":
		return classifyTestArgs(rest, true)
	case "run":
		bestClass := ""
		bestWeight := 0
		skipNext := false
		for i, tok := range rest {
			if skipNext {
				skipNext = false
				continue
			}
			if tok == "--" {
				break
			}
			if isTurboValueFlag(tok) {
				skipNext = true
				continue
			}
			if strings.HasPrefix(tok, "-") {
				continue
			}
			class, heavy := classifyScriptNameHeuristic(tok, rest[i+1:])
			if !heavy {
				continue
			}
			if w, ok := config.ClassWeightMB(class); ok && w > bestWeight {
				bestClass = class
				bestWeight = w
			}
		}
		return bestClass, bestClass != ""
	}
	return "", false
}

func classifyNx(args []string) (string, bool) {
	sub, subIdx := firstNonFlagWithIndex(args)
	if subIdx < 0 {
		return "", false
	}
	rest := args[subIdx+1:]
	switch sub {
	case "build", "affected:build":
		return "build", true
	case "test", "affected:test":
		return classifyTestArgs(rest, true)
	case "run":
		spec, specIdx := firstNonFlagWithIndex(rest)
		if specIdx < 0 {
			return "", false
		}
		target := spec
		if parts := strings.Split(spec, ":"); len(parts) >= 2 && parts[1] != "" {
			target = parts[1]
		}
		return classifyScriptNameHeuristic(target, rest[specIdx+1:])
	case "run-many", "affected":
		for _, a := range rest {
			if a == "-h" || a == "--help" || a == "--version" || a == "--graph" || strings.HasPrefix(a, "--graph=") {
				return "", false
			}
		}
		targets := extractNxTargets(rest)
		if len(targets) == 0 {
			return "", false
		}
		bestClass := ""
		bestWeight := 0
		for _, t := range targets {
			class, heavy := classifyScriptNameHeuristic(t, nil)
			if !heavy {
				continue
			}
			if w, ok := config.ClassWeightMB(class); ok && w > bestWeight {
				bestClass = class
				bestWeight = w
			}
		}
		return bestClass, bestClass != ""
	}
	return "", false
}

func extractNxTargets(args []string) []string {
	var targets []string
	addSplit := func(raw string) {
		for _, part := range strings.Split(raw, ",") {
			p := strings.TrimSpace(part)
			if p != "" {
				targets = append(targets, p)
			}
		}
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-t" || a == "--target" || a == "--targets":
			for i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				addSplit(args[i])
			}
		case strings.HasPrefix(a, "--target="):
			addSplit(strings.TrimPrefix(a, "--target="))
		case strings.HasPrefix(a, "--targets="):
			addSplit(strings.TrimPrefix(a, "--targets="))
		case strings.HasPrefix(a, "-t="):
			addSplit(strings.TrimPrefix(a, "-t="))
		}
	}
	return targets
}

func classifyComposeCLI(args []string) (string, bool) {
	skipNext := false
	for _, a := range args {
		if skipNext {
			skipNext = false
			continue
		}
		switch a {
		case "-f", "--file", "-p", "--project-name", "--env-file", "--profile", "--project-directory":
			skipNext = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		if a == "build" {
			return "build", true
		}
		return "", false
	}
	return "", false
}

func classifyXcodebuild(args []string) (string, bool) {
	for _, a := range args {
		switch a {
		case "-list", "-version", "-showsdks", "-showBuildSettings", "-showdestinations",
			"-help", "-usage", "-checkFirstLaunchStatus", "-license":
			return "", false
		}
	}
	skipNext := false
	hasBuild := false
	hasTest := false
	for _, a := range args {
		if skipNext {
			skipNext = false
			continue
		}
		switch a {
		case "-project", "-workspace", "-scheme", "-target", "-configuration", "-sdk",
			"-destination", "-derivedDataPath", "-resultBundlePath", "-archivePath",
			"-exportPath", "-exportOptionsPlist", "-xcconfig", "-arch", "-jobs",
			"-only-testing", "-skip-testing", "-testPlan", "-clonedSourcePackagesDirPath",
			"-packageCachePath", "-toolchain":
			skipNext = true
			continue
		}
		if strings.HasPrefix(a, "-") || strings.Contains(a, "=") {
			continue
		}
		switch a {
		case "build", "archive", "build-for-testing":
			hasBuild = true
		case "test", "test-without-building":
			hasTest = true
		}
	}
	if hasBuild {
		return "build", true
	}
	if hasTest {
		return "unit", true
	}
	return "", false
}

func classifySwift(args []string) (string, bool) {
	sub, idx := firstNonFlagWithIndex(args)
	if idx < 0 {
		return "", false
	}
	rest := args[idx+1:]
	switch sub {
	case "build":
		return "build", true
	case "test":
		return classifyTestArgs(rest, true)
	}
	return "", false
}

func classifyFlutter(args []string) (string, bool) {
	sub, idx := firstNonFlagWithIndex(args)
	if idx < 0 {
		return "", false
	}
	rest := args[idx+1:]
	switch sub {
	case "build":
		return "build", true
	case "test":
		return classifyTestArgs(rest, true)
	}
	return "", false
}

func classifyCmake(args []string) (string, bool) {
	for _, a := range args {
		if a == "--build" || strings.HasPrefix(a, "--build=") {
			return "build", true
		}
	}
	return "", false
}

func classifyNinja(args []string) (string, bool) {
	for _, a := range args {
		if a == "-h" || a == "--help" || a == "--version" || a == "-n" || a == "--dry-run" || a == "-t" || strings.HasPrefix(a, "-t") {
			return "", false
		}
	}
	return "build", true
}

func classifyBazel(args []string) (string, bool) {
	skipNext := false
	for i, a := range args {
		if skipNext {
			skipNext = false
			continue
		}
		switch a {
		case "--output_base", "--output_user_root", "--bazelrc", "--host_jvm_args":
			skipNext = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		rest := args[i+1:]
		switch a {
		case "build":
			return "build", true
		case "test":
			return classifyTestArgs(rest, true)
		}
		return "", false
	}
	return "", false
}

func classifyBuck2(args []string) (string, bool) {
	sub, idx := firstNonFlagWithIndex(args)
	if idx < 0 {
		return "", false
	}
	rest := args[idx+1:]
	switch sub {
	case "build":
		return "build", true
	case "test":
		return classifyTestArgs(rest, true)
	}
	return "", false
}

func classifyDotnet(args []string) (string, bool) {
	sub, idx := firstNonFlagWithIndex(args)
	if idx < 0 {
		return "", false
	}
	rest := args[idx+1:]
	switch sub {
	case "build", "publish", "pack":
		return "build", true
	case "test":
		return classifyTestArgs(rest, true)
	}
	return "", false
}

func classifyMix(args []string) (string, bool) {
	sub, idx := firstNonFlagWithIndex(args)
	if idx < 0 {
		return "", false
	}
	rest := args[idx+1:]
	switch sub {
	case "compile", "release":
		return "build", true
	case "test":
		return classifyTestArgs(rest, false)
	}
	return "", false
}

func classifyPHP(args []string) (string, bool) {
	first, idx := firstNonFlagWithIndex(args)
	if idx < 0 || filepath.Base(first) != "artisan" {
		return "", false
	}
	rest := args[idx+1:]
	sub, subIdx := firstNonFlagWithIndex(rest)
	if subIdx >= 0 && sub == "test" {
		return classifyTestArgs(rest[subIdx+1:], false)
	}
	return "", false
}

func classifyPython(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		if args[i] == "-m" && i+1 < len(args) {
			mod := args[i+1]
			if mod == "pytest" {
				return classifyTestArgs(args[i+2:], false)
			}
			return "", false
		}
		if !strings.HasPrefix(args[i], "-") {
			return "", false
		}
	}
	return "", false
}

func classifyDocker(args []string) (string, bool) {
	sub, idx := firstNonFlagWithIndex(args)
	if idx < 0 {
		return "", false
	}
	rest := args[idx+1:]
	switch sub {
	case "build":
		return "build", true
	case "buildx":
		if firstNonFlag(rest) == "build" {
			return "build", true
		}
	case "compose":
		return classifyComposeCLI(rest)
	}
	return "", false
}

func classifyGoTest(args []string) (string, bool) {
	// Skip leading "test".
	rest := args
	for i, a := range args {
		if a == "test" {
			rest = args[i+1:]
			break
		}
	}

	hasRace := false
	hasRunFilter := false
	var targets []string
	skipNext := false
	for _, a := range rest {
		if skipNext {
			skipNext = false
			continue
		}
		if a == "-race" {
			hasRace = true
			continue
		}
		if a == "-run" || strings.HasPrefix(a, "-run=") {
			hasRunFilter = true
			if a == "-run" {
				skipNext = true
			}
			continue
		}
		if a == "-count" || a == "-timeout" || a == "-parallel" || a == "-tags" || a == "-coverprofile" || a == "-o" {
			skipNext = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		targets = append(targets, a)
	}

	for _, t := range targets {
		if strings.Contains(t, "...") {
			return "unit", true
		}
		if containsIntegrationMarker(t) {
			return "integration", true
		}
	}
	if hasRace {
		return "unit", true
	}
	// Narrow single-package `-run TestFoo` without -race or ./... stays light.
	if hasRunFilter && len(targets) <= 1 {
		return "", false
	}
	// 1-2 explicit _test.go files without -race stay light.
	if len(targets) > 0 && len(targets) <= 2 && allLookLikeTestFiles(targets) {
		return "", false
	}
	// Bare `go test` or multi-package test run defaults to unit.
	if len(targets) == 0 || len(targets) >= 3 {
		return "unit", true
	}
	return "", false
}

func classifyGradle(args []string) (string, bool) {
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		lower := strings.ToLower(a)
		switch {
		case strings.Contains(lower, "integration") || strings.Contains(lower, "e2e"):
			return "integration", true
		case lower == "build" || strings.HasSuffix(lower, ":build") || lower == "assemble" || strings.HasSuffix(lower, ":assemble"):
			return "build", true
		case lower == "test" || strings.HasSuffix(lower, ":test") || lower == "check" || strings.HasSuffix(lower, ":check"):
			return "unit", true
		}
	}
	return "", false
}

func classifyMaven(args []string) (string, bool) {
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		switch a {
		case "package", "install", "verify", "compile", "test-compile":
			return "build", true
		case "test":
			return "unit", true
		}
	}
	return "", false
}

// classifyTestArgs distinguishes integration/e2e suites, full unit suites, and narrow 1-2 file unit runs.
func classifyTestArgs(args []string, forceHeavy bool) (string, bool) {
	hasCoverageOrAll := false
	var positional []string
	skipNext := false

	for i, a := range args {
		if containsIntegrationMarker(a) {
			return "integration", true
		}
		if skipNext {
			skipNext = false
			continue
		}
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		switch a {
		case "--coverage", "--all", "--watchAll":
			hasCoverageOrAll = true
			continue
		case "-c", "--config", "-t", "--testNamePattern", "-k", "-m", "--project", "--maxWorkers", "-w", "--rootDir", "--testPathPattern":
			if i+1 < len(args) && containsIntegrationMarker(args[i+1]) {
				return "integration", true
			}
			skipNext = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		positional = append(positional, a)
	}

	for _, p := range positional {
		if containsIntegrationMarker(p) {
			return "integration", true
		}
	}

	// Single/dual unit test file invocations (without integration config or full coverage) stay light.
	if !forceHeavy && !hasCoverageOrAll && len(positional) >= 1 && len(positional) <= 2 && allLookLikeTestFiles(positional) {
		return "", false
	}

	return "unit", true
}

func containsIntegrationMarker(s string) bool {
	lower := strings.ToLower(s)
	return strings.Contains(lower, "integration") ||
		strings.Contains(lower, "e2e") ||
		strings.Contains(lower, "end-to-end")
}

func allLookLikeTestFiles(paths []string) bool {
	for _, p := range paths {
		if !looksLikeSingleTestFile(p) {
			return false
		}
	}
	return len(paths) > 0
}

func looksLikeSingleTestFile(p string) bool {
	// Strip optional :line or ::TestCase suffix.
	clean := p
	if idx := strings.Index(clean, "::"); idx >= 0 {
		clean = clean[:idx]
	}
	if idx := strings.LastIndex(clean, ":"); idx > 0 {
		if isDigits(clean[idx+1:]) {
			clean = clean[:idx]
		}
	}
	base := strings.ToLower(filepath.Base(clean))
	if strings.Contains(base, "*") || strings.Contains(base, "?") {
		return false
	}
	for _, suffix := range []string{
		".spec.ts", ".test.ts", ".spec.tsx", ".test.tsx",
		".spec.js", ".test.js", ".spec.jsx", ".test.jsx",
		".spec.mjs", ".test.mjs", ".spec.cjs", ".test.cjs",
		"_test.go", "_test.py", "_spec.rb",
	} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	if strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py") {
		return true
	}
	return false
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func extractShellDashC(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return "", false
		}
		if a == "-c" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'c')) {
			if i+1 < len(args) {
				return args[i+1], true
			}
			return "", false
		}
		if a == "-o" && i+1 < len(args) {
			i++
		}
	}
	return "", false
}

func firstNonFlag(args []string) string {
	s, _ := firstNonFlagWithIndex(args)
	return s
}

func firstNonFlagWithIndex(args []string) (string, int) {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			return a, i
		}
	}
	return "", -1
}

func stripLeadingDoubleDash(args []string) []string {
	if len(args) > 0 && args[0] == "--" {
		return args[1:]
	}
	return args
}

func isEnvAssignToken(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	name := tok[:eq]
	for i := 0; i < len(name); i++ {
		c := name[i]
		if i == 0 && c >= '0' && c <= '9' {
			return false
		}
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func resolveCwd(curCwd, target string) string {
	if target == "" || target == "-" {
		return curCwd
	}
	if filepath.IsAbs(target) {
		return filepath.Clean(target)
	}
	if curCwd == "" {
		return filepath.Clean(target)
	}
	return filepath.Clean(filepath.Join(curCwd, target))
}
