package version

import "runtime/debug"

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
