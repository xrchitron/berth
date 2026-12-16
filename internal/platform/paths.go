package platform

import (
	"os"
	"path/filepath"
	"runtime"
)

// DefaultHomeDir returns the isolated berth state directory.
// It honors BERTH_HOME when set and never touches legacy heavy-run paths.
func DefaultHomeDir() (string, error) {
	if env := os.Getenv("BERTH_HOME"); env != "" {
		return env, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return defaultHomeDirForOS(runtime.GOOS, home, os.Getenv("XDG_DATA_HOME")), nil
}

func defaultHomeDirForOS(goos, home, xdgDataHome string) string {
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "berth")
	default:
		if xdgDataHome != "" {
			return filepath.Join(xdgDataHome, "berth")
		}
		return filepath.Join(home, ".local", "share", "berth")
	}
}
