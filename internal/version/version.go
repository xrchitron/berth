package version

import (
	"runtime/debug"
	"strconv"
	"strings"
)

// Version can be overridden at build time via -ldflags "-X github.com/xrchitron/berth/internal/version.Version=v0.1.0".
var Version = "dev"

// Info describes build metadata returned by `berth version`.
type Info struct {
	Version  string `json:"version"`
	Revision string `json:"revision,omitempty"`
	GoOS     string `json:"goos,omitempty"`
	GoArch   string `json:"goarch,omitempty"`
}

// Current returns the effective binary version string.
func Current() string {
	if Version != "" && Version != "dev" {
		return Version
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			return bi.Main.Version
		}
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				return "dev-" + s.Value[:7]
			}
		}
	}
	return "dev"
}

// ParseReleaseSemver parses a strict release version ("MAJOR.MINOR.PATCH" or "vMAJOR.MINOR.PATCH").
// Pre-release, build-metadata, and development strings ("dev", "dev-*") return ok=false.
func ParseReleaseSemver(raw string) ([3]int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "dev" || strings.HasPrefix(s, "dev-") {
		return [3]int{}, false
	}
	s = strings.TrimPrefix(s, "v")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, p := range parts {
		if p == "" || (len(p) > 1 && p[0] == '0') {
			return [3]int{}, false
		}
		for j := 0; j < len(p); j++ {
			if p[j] < '0' || p[j] > '9' {
				return [3]int{}, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

// IsNewerRelease reports whether candidate and running are both valid release semvers
// and candidate is strictly newer than running.
func IsNewerRelease(candidate, running string) bool {
	cand, okA := ParseReleaseSemver(candidate)
	run, okB := ParseReleaseSemver(running)
	if !okA || !okB {
		return false
	}
	for i := 0; i < 3; i++ {
		if cand[i] != run[i] {
			return cand[i] > run[i]
		}
	}
	return false
}
