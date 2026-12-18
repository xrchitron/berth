//go:build !darwin && !linux

package platform

import "time"

func TotalRAMBytes() uint64                             { return 0 }
func ReadMemoryMetrics() (MemoryMetrics, error)         { return MemoryMetrics{}, ErrUnsupportedOS }
func ReadSwapSummary() string                           { return "unavailable" }
func FootprintDiagnostics() (string, error)             { return "", ErrUnsupportedOS }
func ProcessTreeFootprint(int) (FootprintSample, error) { return FootprintSample{}, ErrUnsupportedOS }
func ListProcessTree(int) []int                         { return nil }
func PidStartTime(int) (string, error)                  { return "", ErrUnsupportedOS }
func IsProcessPIDAlive(int) bool                        { return false }
func IsProcessAlive(int, string) bool                   { return false }
func MaxNiceValue() int                                 { return 19 }
func CurrentProcessNice() (int, error)                  { return 0, ErrUnsupportedOS }
func ApplyBackgroundPriority(int, int) error            { return ErrUnsupportedOS }
func TerminateProcessTree(int, int, time.Duration)      {}
func ListRunningTestProcesses() []RunningProcess        { return nil }
func ListDockerComposeProjects() ([]ComposeProject, error) {
	return nil, ErrUnsupportedOS
}

type FileLock struct{}

func OpenFileLock(string) (*FileLock, error) { return nil, ErrUnsupportedOS }
func (*FileLock) TryLock() (bool, error)     { return false, ErrUnsupportedOS }
func (*FileLock) Lock() error                { return ErrUnsupportedOS }
func (*FileLock) Unlock() error              { return ErrUnsupportedOS }
func (*FileLock) Close() error               { return ErrUnsupportedOS }
func (*FileLock) ReadProgress() uint64       { return 0 }
func (*FileLock) TouchProgress()             {}

func lookupProcessDetails(int) (ProcessInfo, bool) { return ProcessInfo{}, false }
