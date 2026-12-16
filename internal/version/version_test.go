package version_test

import (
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
