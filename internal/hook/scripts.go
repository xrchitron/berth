package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/xrchitron/berth/internal/config"
)

const maxScriptExpandDepth = 3

// RepoRules represents optional repo-local overrides in .orca/berth.json.
type RepoRules struct {
	Heavy map[string][]string `json:"heavy"`
	Light []string            `json:"light"`
}

type packageJSON struct {
	Scripts map[string]string `json:"scripts"`
}

type resolverCache struct {
	pkgByDir   map[string]*packageJSON
	rulesByDir map[string]*RepoRules
}

func newResolverCache() *resolverCache {
	return &resolverCache{
		pkgByDir:   make(map[string]*packageJSON),
		rulesByDir: make(map[string]*RepoRules),
	}
}

// findPackageScripts walks up from cwd (stopping at git root or filesystem root)
// to locate the nearest package.json and return its scripts map.
func (c *resolverCache) findPackageScripts(cwd string) map[string]string {
	if cwd == "" {
		return nil
	}
	dir := filepath.Clean(cwd)
	if pkg, ok := c.pkgByDir[dir]; ok {
		if pkg == nil {
			return nil
		}
		return pkg.Scripts
	}

	cur := dir
	for {
		p := filepath.Join(cur, "package.json")
		if raw, err := os.ReadFile(p); err == nil {
			var pkg packageJSON
			if err := json.Unmarshal(raw, &pkg); err == nil {
				c.pkgByDir[dir] = &pkg
				return pkg.Scripts
			}
		}
		if hasGitRoot(cur) {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	c.pkgByDir[dir] = nil
	return nil
}

// findRepoRules walks up from cwd to find .orca/berth.json.
func (c *resolverCache) findRepoRules(cwd string) *RepoRules {
	if cwd == "" {
		return nil
	}
	dir := filepath.Clean(cwd)
	if rules, ok := c.rulesByDir[dir]; ok {
		return rules
	}

	cur := dir
	for {
		p := filepath.Join(cur, ".orca", "berth.json")
		if raw, err := os.ReadFile(p); err == nil {
			var rules RepoRules
			if err := json.Unmarshal(raw, &rules); err == nil {
				c.rulesByDir[dir] = &rules
				return &rules
			}
		}
		if hasGitRoot(cur) {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	c.rulesByDir[dir] = nil
	return nil
}

func hasGitRoot(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// matchRepoRules checks .orca/berth.json light/heavy rules against argv.
// Returns (class, heavy, matched).
func matchRepoRules(rules *RepoRules, argv []string) (string, bool, bool) {
	if rules == nil || len(argv) == 0 {
		return "", false, false
	}
	for _, pat := range rules.Light {
		if matchCommandPattern(pat, argv) {
			return "", false, true
		}
	}
	bestClass := ""
	bestWeight := 0
	for class, patterns := range rules.Heavy {
		w, valid := config.ClassWeightMB(class)
		if !valid {
			continue
		}
		for _, pat := range patterns {
			if matchCommandPattern(pat, argv) && w > bestWeight {
				bestClass = class
				bestWeight = w
			}
		}
	}
	if bestClass != "" {
		return bestClass, true, true
	}
	return "", false, false
}

// matchCommandPattern matches a rule pattern (e.g. "tsc --noEmit", "my-build", "pnpm run check")
// against argv by checking basename for token 0 and exact prefix for subsequent tokens.
func matchCommandPattern(pattern string, argv []string) bool {
	patTokens := strings.Fields(strings.TrimSpace(pattern))
	if len(patTokens) == 0 || len(argv) < len(patTokens) {
		return false
	}
	cmdBase := filepath.Base(argv[0])
	if patTokens[0] != argv[0] && patTokens[0] != cmdBase {
		return false
	}
	for i := 1; i < len(patTokens); i++ {
		if argv[i] != patTokens[i] {
			return false
		}
	}
	return true
}
