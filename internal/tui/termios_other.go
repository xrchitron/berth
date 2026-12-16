//go:build !darwin && !linux

package tui

import "errors"

type termState struct{}

func isTerminal(fd int) bool { return false }

func terminalSize(fd int) (width, height int, ok bool) { return 0, 0, false }

func makeRaw(fd int) (*termState, error) {
	return nil, errors.New("raw terminal mode is only supported on macOS and Linux")
}

func restoreTerm(fd int, state *termState) error { return nil }
