package version_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/xrchitron/berth/internal/version"
)

func TestIsNewerReleaseComparesStrictReleaseSemversOnly(t *testing.T) {
	cases := []struct {
		name      string
		candidate string
		running   string
		want      bool
	}{
		{"minor upgrade bare semver", "0.2.0", "0.1.0", true},
		{"patch upgrade with v prefix", "v0.1.2", "0.1.1", true},
		{"major upgrade", "1.0.0", "v0.9.9", true},
		{"multi-digit minor", "0.10.0", "0.2.0", true},
		{"equal versions", "0.2.0", "v0.2.0", false},
		{"older candidate than running daemon", "0.1.0", "0.2.0", false},
		{"dev candidate never upgrades release daemon", "dev", "0.1.0", false},
		{"dev-sha candidate never upgrades release daemon", "dev-abc1234", "0.1.0", false},
		{"release candidate never upgrades dev-sha daemon", "0.2.0", "dev-abc1234", false},
		{"two different dev-sha builds never upgrade each other", "dev-1111111", "dev-2222222", false},
		{"prerelease ci tag ignored", "0.2.0-ci", "0.1.0", false},
		{"go pseudo-version ignored", "v0.2.1-0.20261216000000-abcdef123456", "0.1.0", false},
		{"non-semver test version ignored", "test-2.0", "0.1.0", false},
		{"empty version ignored", "", "0.1.0", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := version.IsNewerRelease(tc.candidate, tc.running); got != tc.want {
				t.Fatalf("IsNewerRelease(%q, %q) = %v, want %v", tc.candidate, tc.running, got, tc.want)
			}
		})
	}
}

func repoRootFromVersionTest(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
}

func TestManifestVersionsStayInSyncAndHerdrSchemaIsValid(t *testing.T) {
	root := repoRootFromVersionTest(t)

	orcaRaw, err := os.ReadFile(filepath.Join(root, "orca-plugin.json"))
	if err != nil {
		t.Fatalf("read orca-plugin.json: %v", err)
	}
	var orcaManifest struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(orcaRaw, &orcaManifest); err != nil {
		t.Fatalf("parse orca-plugin.json: %v", err)
	}

	herdrRaw, err := os.ReadFile(filepath.Join(root, "herdr-plugin.toml"))
	if err != nil {
		t.Fatalf("read herdr-plugin.toml: %v", err)
	}
	herdrText := string(herdrRaw)

	extractTopLevel := func(key string) string {
		re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `\s*=\s*"([^"]+)"`)
		m := re.FindStringSubmatch(herdrText)
		if len(m) != 2 {
			return ""
		}
		return m[1]
	}

	herdrVersion := extractTopLevel("version")
	if herdrVersion == "" {
		t.Fatal("herdr-plugin.toml missing top-level version")
	}
	if herdrVersion != orcaManifest.Version {
		t.Fatalf("manifest version drift: herdr-plugin.toml=%q != orca-plugin.json=%q", herdrVersion, orcaManifest.Version)
	}
	if _, ok := version.ParseReleaseSemver(herdrVersion); !ok {
		t.Fatalf("herdr-plugin.toml version %q is not a valid release semver", herdrVersion)
	}

	vscodeRaw, err := os.ReadFile(filepath.Join(root, "apps", "vscode-extension", "package.json"))
	if err != nil {
		t.Fatalf("read apps/vscode-extension/package.json: %v", err)
	}
	var vscodeManifest struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(vscodeRaw, &vscodeManifest); err != nil {
		t.Fatalf("parse apps/vscode-extension/package.json: %v", err)
	}
	if vscodeManifest.Version != orcaManifest.Version {
		t.Fatalf("manifest version drift: apps/vscode-extension/package.json=%q != orca-plugin.json=%q", vscodeManifest.Version, orcaManifest.Version)
	}

	gradleRaw, err := os.ReadFile(filepath.Join(root, "apps", "jetbrains-plugin", "gradle.properties"))
	if err != nil {
		t.Fatalf("read apps/jetbrains-plugin/gradle.properties: %v", err)
	}
	gradleMatch := regexp.MustCompile(`(?m)^pluginVersion\s*=\s*(\S+)`).FindStringSubmatch(string(gradleRaw))
	if len(gradleMatch) != 2 {
		t.Fatal("apps/jetbrains-plugin/gradle.properties missing pluginVersion")
	}
	if gradleMatch[1] != orcaManifest.Version {
		t.Fatalf("manifest version drift: apps/jetbrains-plugin/gradle.properties=%q != orca-plugin.json=%q", gradleMatch[1], orcaManifest.Version)
	}

	for _, key := range []string{"id", "name", "min_herdr_version", "description"} {
		if extractTopLevel(key) == "" {
			t.Errorf("herdr-plugin.toml missing required top-level field %q", key)
		}
	}
	for _, section := range []string{"[[build]]", "[[panes]]", "[[actions]]", `placement = "popup"`, `placement = "split"`} {
		if !strings.Contains(herdrText, section) {
			t.Errorf("herdr-plugin.toml missing expected entry %q", section)
		}
	}

	// Verify unique [[actions]] IDs (Herdr rejects duplicate action IDs).
	actionBlockRe := regexp.MustCompile(`(?s)\[\[actions\]\].*?id\s*=\s*"([^"]+)"`)
	seenActions := map[string]bool{}
	for _, m := range actionBlockRe.FindAllStringSubmatch(herdrText, -1) {
		id := m[1]
		if seenActions[id] {
			t.Errorf("duplicate [[actions]] id %q in herdr-plugin.toml", id)
		}
		seenActions[id] = true
	}
	for _, want := range []string{"open-popup", "open-split", "setup", "doctor"} {
		if !seenActions[want] {
			t.Errorf("herdr-plugin.toml missing expected action %q", want)
		}
	}

	// Verify executable scripts exist for Herdr and tmux plugins.
	for _, rel := range []string{"berth.tmux", "contrib/tmux/berth.tmux", "scripts/herdr-install.sh", "scripts/herdr-berth.sh"} {
		info, err := os.Stat(filepath.Join(root, rel))
		if err != nil {
			t.Errorf("missing script %s: %v", rel, err)
			continue
		}
		if info.Mode()&0o111 == 0 {
			t.Errorf("script %s is not executable (mode %o)", rel, info.Mode())
		}
	}
}
