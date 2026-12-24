package daemon

import (
	"time"

	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/store"
)

// ClientMsg is a single NDJSON message sent from CLI client to daemon.
type ClientMsg struct {
	Type          string             `json:"type"`
	ID            uint64             `json:"id,omitempty"`
	Mode          gate.Mode          `json:"mode,omitempty"`
	Label         string             `json:"label,omitempty"`
	Target        string             `json:"target,omitempty"`
	Key           string             `json:"key,omitempty"`
	NormalizedCmd string             `json:"normalizedCmd,omitempty"`
	Class         string             `json:"class,omitempty"`
	ExplicitGB    float64            `json:"explicitGB,omitempty"`
	Priority      gate.Priority      `json:"priority,omitempty"`
	Source        string             `json:"source,omitempty"`
	SessionID     string             `json:"sessionId,omitempty"`
	PID           int                `json:"pid,omitempty"`
	PIDStart      string             `json:"pidStart,omitempty"`
	Detached      bool               `json:"detached,omitempty"`
	TTLSec        int                `json:"ttlSec,omitempty"`
	Policy        string             `json:"policy,omitempty"`
	CurrentMB     int                `json:"currentMB,omitempty"`
	PeakMB        int                `json:"peakMB,omitempty"`
	WaitMs        int64              `json:"waitMs,omitempty"`
	DurationMs    int64              `json:"durationMs,omitempty"`
	ExitCode      int                `json:"exitCode,omitempty"`
	Outcome       string             `json:"outcome,omitempty"`
	Reset         bool               `json:"reset,omitempty"`
	WindowSec     int                `json:"windowSec,omitempty"`
	Limit         int                `json:"limit,omitempty"`
	ShadowEntry   *store.ShadowEntry `json:"shadowEntry,omitempty"`
}

// ServerMsg is a single NDJSON message sent from daemon to CLI client.
type ServerMsg struct {
	Type           string          `json:"type"`
	Version        string          `json:"version,omitempty"`
	ID             uint64          `json:"id,omitempty"`
	Label          string          `json:"label,omitempty"`
	Position       int             `json:"position,omitempty"`
	Reason         string          `json:"reason,omitempty"`
	RetryAfterSec  int             `json:"retryAfterSec,omitempty"`
	EstimateMB     int             `json:"estimateMB,omitempty"`
	EstimateSource string          `json:"estimateSource,omitempty"`
	ETASec         int             `json:"etaSec,omitempty"`
	Granted         bool            `json:"granted,omitempty"`
	Forced          bool            `json:"forced,omitempty"`
	AlreadyRunning  bool            `json:"alreadyRunning,omitempty"`
	AlreadyFinished bool            `json:"alreadyFinished,omitempty"`
	TerminalState   string          `json:"terminalState,omitempty"`
	Outcome         string          `json:"outcome,omitempty"`
	NonBlocking     bool            `json:"nonBlocking,omitempty"`
	Inherited      bool            `json:"inherited,omitempty"`
	InheritedFrom  string          `json:"inheritedFrom,omitempty"`
	Renewed        bool            `json:"renewed,omitempty"`
	ExpiresAt      *time.Time      `json:"expiresAt,omitempty"`
	Message        string          `json:"message,omitempty"`
	Released       bool            `json:"released,omitempty"`
	Remaining      string          `json:"remaining,omitempty"`
	WouldAdmit     bool            `json:"wouldAdmit,omitempty"`
	Status         *StatusResponse `json:"status,omitempty"`
	Stats          *StatsResponse  `json:"stats,omitempty"`
}

// HolderView describes an active exec holder in status JSON.
type HolderView struct {
	ID             uint64        `json:"id"`
	Token          uint64        `json:"token,omitempty"`
	Label          string        `json:"label"`
	Key            string        `json:"key,omitempty"`
	Source         string        `json:"source,omitempty"`
	Priority       gate.Priority `json:"priority,omitempty"`
	EstimateMB     int           `json:"estimateMB"`
	CurrentMB      int           `json:"currentMB,omitempty"`
	EstimateSource string        `json:"estimateSource,omitempty"`
	PID            int           `json:"pid,omitempty"`
	Since          time.Time     `json:"since"`
	ElapsedSec     int           `json:"elapsedSec"`
	AvgDurationMs  int64         `json:"avgDurationMs,omitempty"`
	InheritedFrom  string        `json:"inheritedFrom,omitempty"`
	Forced         bool          `json:"forced,omitempty"`
	NonBlocking    bool          `json:"nonBlocking,omitempty"`
}

// LeaseView describes an active acquire stack lease in status JSON.
type LeaseView struct {
	ID           uint64    `json:"id"`
	Label        string    `json:"label"`
	Source       string    `json:"source,omitempty"`
	WeightMB     int       `json:"weightMB"`
	SessionID    string    `json:"sessionId,omitempty"`
	OwnerPID     int       `json:"ownerPid,omitempty"`
	Detached     bool      `json:"detached,omitempty"`
	Since        time.Time `json:"since"`
	ExpiresAt    time.Time `json:"expiresAt"`
	HeldSec      int       `json:"heldSec"`
	ExpiresInSec int       `json:"expiresInSec"`
	Shadow       bool      `json:"shadow,omitempty"`
	Forced       bool      `json:"forced,omitempty"`
	NonBlocking  bool      `json:"nonBlocking,omitempty"`
}

// StatusResponse is the JSON schema returned by `berth status --json` and consumed by the Orca plugin.
type StatusResponse struct {
	DaemonVersion   string                    `json:"daemonVersion"`
	DaemonPID       int                       `json:"daemonPid,omitempty"`
	Mode            string                    `json:"mode"` // "daemon" or "fallback"
	Policy          string                    `json:"policy"`
	BudgetMB        int                       `json:"budgetMB"`
	HeldMB          int                       `json:"heldMB"`
	RemainingMB     int                       `json:"remainingMB"`
	MinFreePct      int                       `json:"minFreePct"`
	SettleSec       int                       `json:"settleSec"`
	MaxCPUPct       int                       `json:"maxCpuPct"` // Deprecated: CPU usage is informational only and never gates admission (always 0).
	CPUPct          *int                      `json:"cpuPct,omitempty"`
	CPUs            int                       `json:"cpus,omitempty"`
	Memory          platform.MemoryMetrics    `json:"memory"`
	Swap            string                    `json:"swap,omitempty"`
	Running         []HolderView              `json:"running"`
	Leases          []LeaseView               `json:"leases"`
	Waiting         []gate.WaiterSnapshot     `json:"waiting"`
	TestProcesses   []platform.RunningProcess `json:"testProcesses,omitempty"`
	ComposeProjects []platform.ComposeProject `json:"composeProjects,omitempty"`
	ComposeError    string                    `json:"composeError,omitempty"`
}

// LearnedKeyStat summarizes learned P90 data for one command key.
type LearnedKeyStat struct {
	Key            string    `json:"key"`
	Display        string    `json:"display"`
	Label          string    `json:"label"`
	SampleCount    int       `json:"sampleCount"`
	EstimateMB     int       `json:"estimateMB"`
	EstimateSource string    `json:"estimateSource"`
	LastPeakMB     int       `json:"lastPeakMB"`
	AvgDurationMs  int64     `json:"avgDurationMs,omitempty"`
	LastSeen       time.Time `json:"lastSeen,omitempty"`
}

// TelemetrySummary aggregates completed runs for Policy A/B comparison.
type TelemetrySummary struct {
	TotalRuns          int                    `json:"totalRuns"`
	LearnedRuns        int                    `json:"learnedRuns"`
	StaticRuns         int                    `json:"staticRuns"`
	CoveragePct        float64                `json:"coveragePct"`
	AvgErrorMB         int                    `json:"avgErrorMB"`
	TotalWaitMs        int64                  `json:"totalWaitMs"`
	CriticalExcursions int                    `json:"criticalExcursions"`
	Recent             []store.TelemetryEntry `json:"recent"`
}

// ShadowSummary aggregates Shadow Mode counterfactual runs.
type ShadowSummary struct {
	TotalRuns           int                 `json:"totalRuns"`
	CoveragePct         float64             `json:"coveragePct"`
	WouldWaitCount      int                 `json:"wouldWaitCount"`
	AvgSavedWeightMB    int                 `json:"avgSavedWeightMB"`
	AvgWaitDeltaMs      int64               `json:"avgWaitDeltaMs"`
	CriticalExcursions  int                 `json:"criticalExcursions"`
	FootprintSuccessPct float64             `json:"footprintSuccessPct"`
	Recent              []store.ShadowEntry `json:"recent"`
}

// StatsResponse is the JSON schema returned by `berth stats --json`.
type StatsResponse struct {
	Policy            string           `json:"policy"`
	MinSamples        int              `json:"minSamples"`
	P90SafetyMargin   float64          `json:"p90SafetyMargin"`
	LearnedTotalCount int              `json:"learnedTotalCount"`
	Learned           []LearnedKeyStat `json:"learned"`
	Telemetry         TelemetrySummary `json:"telemetry"`
	Shadow            ShadowSummary    `json:"shadow"`
}
