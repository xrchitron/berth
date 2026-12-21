package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/xrchitron/berth/internal/config"
)

const (
	minLearnedMB       = 256
	rollingJSONLMaxCap = 5000
)

// Sample records one observed execution's peak physical memory footprint.
type Sample struct {
	Timestamp  time.Time `json:"timestamp"`
	PeakMB     int       `json:"peakMB"`
	DurationMs int64     `json:"durationMs"`
	Outcome    string    `json:"outcome"`
}

// KeyRecord groups learned samples for a single learning key.
type KeyRecord struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Samples []Sample `json:"samples"`
}

type samplesFile struct {
	Version int                   `json:"version"`
	Keys    map[string]*KeyRecord `json:"keys"`
}

// Lease represents a persisted acquire lease stored in leases.json.
type Lease struct {
	ID            uint64    `json:"id"`
	Label         string    `json:"label"`
	WeightMB      int       `json:"weightMB"`
	Source        string    `json:"source,omitempty"`
	SessionID     string    `json:"sessionId,omitempty"`
	OwnerPID      int       `json:"ownerPid,omitempty"`
	OwnerPIDStart string    `json:"ownerPidStart,omitempty"`
	Detached      bool      `json:"detached,omitempty"`
	Since         time.Time `json:"since"`
	ExpiresAt     time.Time `json:"expiresAt"`
	Shadow        bool      `json:"shadow,omitempty"`
	Forced        bool      `json:"forced,omitempty"`
}

type leasesFile struct {
	Version int     `json:"version"`
	Leases  []Lease `json:"leases"`
}

// TelemetryEntry records one completed scheduled execution for stats and policy A/B comparison.
type TelemetryEntry struct {
	Timestamp         time.Time `json:"timestamp"`
	Label             string    `json:"label"`
	Key               string    `json:"key"`
	Class             string    `json:"class,omitempty"`
	Policy            string    `json:"policy"`
	EstimateMB        int       `json:"estimateMB"`
	EstimateSource    string    `json:"estimateSource"`
	LearnedEstimateMB int       `json:"learnedEstimateMB,omitempty"`
	StaticEstimateMB  int       `json:"staticEstimateMB,omitempty"`
	PeakMB            int       `json:"peakMB"`
	WaitMs            int64     `json:"waitMs"`
	DurationMs        int64     `json:"durationMs"`
	ExitCode          int       `json:"exitCode"`
	Outcome           string    `json:"outcome"`
	Inherited         bool      `json:"inherited,omitempty"`
	Forced            bool      `json:"forced,omitempty"`
	PressureAtStart   string    `json:"pressureAtStart,omitempty"`
	PressureAtEnd     string    `json:"pressureAtEnd,omitempty"`
}

// ShadowEntry records one Shadow Mode counterfactual comparison (used by M2 observe and M3 panel).
type ShadowEntry struct {
	Timestamp           time.Time `json:"timestamp"`
	Label               string    `json:"label"`
	Key                 string    `json:"key"`
	Class               string    `json:"class,omitempty"`
	HeavyRunWeightMB    int       `json:"heavyRunWeightMB"`
	HeavyRunWaitMs      int64     `json:"heavyRunWaitMs"`
	BerthEstimateMB     int       `json:"berthEstimateMB"`
	BerthEstimateSource string    `json:"berthEstimateSource"`
	BerthWouldAdmit     bool      `json:"berthWouldAdmit"`
	BerthWaitReason     string    `json:"berthWaitReason,omitempty"`
	PeakMB              int       `json:"peakMB"`
	DurationMs          int64     `json:"durationMs"`
	Outcome             string    `json:"outcome"`
	PressureAtStart     string    `json:"pressureAtStart,omitempty"`
	PressureAtEnd       string    `json:"pressureAtEnd,omitempty"`
}

// EstimateRequest specifies the inputs for memory weight estimation.
type EstimateRequest struct {
	Key          string
	Label        string
	Class        string
	ExplicitGB   float64
	Policy       string
	MinSamples   int
	SafetyMargin float64
}

// EstimateResult returns the chosen weight and counterfactuals for telemetry.
type EstimateResult struct {
	EstimateMB    int    `json:"estimateMB"`
	Source        string `json:"source"`
	LearnedMB     int    `json:"learnedMB,omitempty"`
	StaticMB      int    `json:"staticMB,omitempty"`
	SampleCount   int    `json:"sampleCount"`
	AvgDurationMs int64  `json:"avgDurationMs,omitempty"`
}

// Store manages atomic persistence of samples, leases, telemetry, and shadow logs under BERTH_HOME.
type Store struct {
	mu        sync.RWMutex
	homeDir   string
	keep      int
	decayDays int
	keys      map[string]*KeyRecord
}

// Open initializes a Store rooted at homeDir and loads existing samples.json if present.
func Open(homeDir string, keep int, decayDays int) (*Store, error) {
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		return nil, fmt.Errorf("create berth home %s: %w", homeDir, err)
	}
	if keep <= 0 {
		keep = config.DefaultSampleKeep
	}
	if decayDays <= 0 {
		decayDays = config.DefaultSampleDecayDays
	}
	s := &Store{
		homeDir:   homeDir,
		keep:      keep,
		decayDays: decayDays,
		keys:      make(map[string]*KeyRecord),
	}
	if err := s.loadSamplesLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) samplesPath() string   { return filepath.Join(s.homeDir, "samples.json") }
func (s *Store) leasesPath() string    { return filepath.Join(s.homeDir, "leases.json") }
func (s *Store) telemetryPath() string { return filepath.Join(s.homeDir, "telemetry.jsonl") }
func (s *Store) shadowPath() string    { return filepath.Join(s.homeDir, "shadow.jsonl") }

func (s *Store) loadSamplesLocked() error {
	raw, err := os.ReadFile(s.samplesPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read samples.json: %w", err)
	}
	var sf samplesFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		return fmt.Errorf("parse samples.json: %w", err)
	}
	if sf.Keys != nil {
		s.keys = sf.Keys
	}
	return nil
}

// RecordSample appends a learnable sample (PeakMB > 0 and Outcome != "timeout") and trims to Keep.
func (s *Store) RecordSample(key, label string, sample Sample) bool {
	if key == "" || sample.PeakMB <= 0 || sample.Outcome == "timeout" {
		return false
	}
	if sample.Timestamp.IsZero() {
		sample.Timestamp = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.keys[key]
	if !ok {
		rec = &KeyRecord{Key: key, Label: label}
		s.keys[key] = rec
	}
	if label != "" {
		rec.Label = label
	}
	rec.Samples = append(rec.Samples, sample)
	if len(rec.Samples) > s.keep {
		rec.Samples = append([]Sample(nil), rec.Samples[len(rec.Samples)-s.keep:]...)
	}
	return true
}

// SaveSamples atomically persists samples.json.
func (s *Store) SaveSamples() error {
	s.mu.RLock()
	sf := samplesFile{
		Version: 1,
		Keys:    s.keys,
	}
	data, err := json.MarshalIndent(sf, "", "  ")
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	return atomicWriteFile(s.samplesPath(), append(data, '\n'))
}

// ResetSamples clears all learned samples and persists an empty samples.json.
func (s *Store) ResetSamples() error {
	s.mu.Lock()
	s.keys = make(map[string]*KeyRecord)
	s.mu.Unlock()
	return s.SaveSamples()
}

// Records returns a deep copy of all stored KeyRecords for stats rendering.
func (s *Store) Records() map[string]KeyRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]KeyRecord, len(s.keys))
	for k, v := range s.keys {
		copied := *v
		copied.Samples = append([]Sample(nil), v.Samples...)
		out[k] = copied
	}
	return out
}

// Estimate computes the admission weight in MB following the spec §5.3 fallback chain.
func (s *Store) Estimate(req EstimateRequest, now time.Time) EstimateResult {
	minSamples := req.MinSamples
	if minSamples <= 0 {
		minSamples = config.DefaultMinSamples
	}
	margin := req.SafetyMargin
	if margin < 1.0 {
		margin = config.DefaultP90SafetyMargin
	}
	policy := req.Policy
	if policy == "" {
		policy = config.PolicyLearned
	}

	staticMB, staticSrc := resolveStaticWeight(req.Class)

	s.mu.RLock()
	valid := s.validSamplesLocked(req.Key, now)
	learnedMB, hasLearned := computeP90MB(valid, minSamples, margin)
	avgDur := averageDurationMs(valid)
	var priorMB int
	var hasPrior bool
	if !hasLearned && req.Class == "" {
		priorMB, hasPrior = s.priorLocked(req.Key, req.Label, now, margin)
	}
	s.mu.RUnlock()

	res := EstimateResult{
		LearnedMB:     learnedMB,
		StaticMB:      staticMB,
		SampleCount:   len(valid),
		AvgDurationMs: avgDur,
	}

	// 1. Explicit --gb always wins regardless of policy.
	if req.ExplicitGB > 0 {
		res.EstimateMB = config.GBToMB(req.ExplicitGB)
		res.Source = "explicit-gb"
		return res
	}

	// Static policy skips learned-p90 and prior while retaining counterfactuals above.
	if policy == config.PolicyStatic {
		res.EstimateMB = staticMB
		res.Source = staticSrc
		return res
	}

	// 2. Learned P90 once minSamples is met.
	if hasLearned {
		res.EstimateMB = learnedMB
		res.Source = "learned-p90"
		return res
	}

	// 3. Explicit --class beats cross-repo prior when this key has < minSamples.
	if req.Class != "" {
		res.EstimateMB = staticMB
		res.Source = "class"
		return res
	}

	// 4. Cross-repo / same-tool prior when no class was given.
	if hasPrior {
		res.EstimateMB = priorMB
		res.Source = "prior"
		return res
	}

	// 5. Default fallback (build = 4.0 GB).
	res.EstimateMB = staticMB
	res.Source = "default"
	return res
}

func resolveStaticWeight(class string) (int, string) {
	if class != "" {
		if w, ok := config.ClassWeightMB(class); ok {
			return w, "class"
		}
	}
	w, _ := config.ClassWeightMB(config.DefaultClass)
	return w, "default"
}

func (s *Store) validSamplesLocked(key string, now time.Time) []Sample {
	rec, ok := s.keys[key]
	if !ok || len(rec.Samples) == 0 {
		return nil
	}
	cutoff := now.Add(-time.Duration(s.decayDays) * 24 * time.Hour)
	var valid []Sample
	for _, sm := range rec.Samples {
		if sm.PeakMB <= 0 || sm.Outcome == "timeout" {
			continue
		}
		if !sm.Timestamp.IsZero() && sm.Timestamp.Before(cutoff) {
			continue
		}
		valid = append(valid, sm)
	}
	return valid
}

// computeP90MB applies nearest-rank P90 * safetyMargin, rounded up to 100 MB, floor 256 MB.
func computeP90MB(valid []Sample, minSamples int, margin float64) (int, bool) {
	if len(valid) < minSamples {
		return 0, false
	}
	peaks := make([]int, len(valid))
	for i, sm := range valid {
		peaks[i] = sm.PeakMB
	}
	sort.Ints(peaks)
	idx := int(math.Ceil(0.90*float64(len(peaks)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(peaks) {
		idx = len(peaks) - 1
	}
	return applyMarginAndRound(peaks[idx], margin), true
}

func applyMarginAndRound(rawMB int, margin float64) int {
	scaled := float64(rawMB) * margin
	rounded := int(math.Ceil(scaled/100.0)) * 100
	if rounded < minLearnedMB {
		return minLearnedMB
	}
	return rounded
}

func averageDurationMs(samples []Sample) int64 {
	if len(samples) == 0 {
		return 0
	}
	var sum int64
	var cnt int64
	for _, sm := range samples {
		if sm.DurationMs > 0 {
			sum += sm.DurationMs
			cnt++
		}
	}
	if cnt == 0 {
		return 0
	}
	return sum / cnt
}

// priorLocked derives a fallback estimate from other keys sharing the same label, tool+subcommand, or tool.
func (s *Store) priorLocked(selfKey, label string, now time.Time, margin float64) (int, bool) {
	tokens := strings.Fields(label)
	if len(tokens) == 0 {
		return 0, false
	}
	tool := tokens[0]
	toolSub := ""
	if len(tokens) >= 2 {
		toolSub = tokens[0] + " " + tokens[1]
	}

	var exactPeaks, subPeaks, toolPeaks []int
	for k := range s.keys {
		if k == selfKey {
			continue
		}
		rec := s.keys[k]
		valid := s.validSamplesLocked(k, now)
		if len(valid) == 0 {
			continue
		}
		recTokens := strings.Fields(rec.Label)
		if len(recTokens) == 0 {
			continue
		}
		for _, sm := range valid {
			if rec.Label == label {
				exactPeaks = append(exactPeaks, sm.PeakMB)
			} else if toolSub != "" && len(recTokens) >= 2 && recTokens[0]+" "+recTokens[1] == toolSub {
				subPeaks = append(subPeaks, sm.PeakMB)
			} else if recTokens[0] == tool {
				toolPeaks = append(toolPeaks, sm.PeakMB)
			}
		}
	}

	for _, bucket := range [][]int{exactPeaks, subPeaks, toolPeaks} {
		if len(bucket) > 0 {
			sort.Ints(bucket)
			mid := bucket[len(bucket)/2]
			return applyMarginAndRound(mid, margin), true
		}
	}
	return 0, false
}

// SaveLeases atomically persists active acquire leases to leases.json.
func (s *Store) SaveLeases(leases []Lease) error {
	lf := leasesFile{Version: 1, Leases: leases}
	if lf.Leases == nil {
		lf.Leases = []Lease{}
	}
	data, err := json.MarshalIndent(lf, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(s.leasesPath(), append(data, '\n'))
}

// LoadLiveLeases loads non-expired acquire leases from leases.json.
func (s *Store) LoadLiveLeases(now time.Time) ([]Lease, error) {
	raw, err := os.ReadFile(s.leasesPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read leases.json: %w", err)
	}
	var lf leasesFile
	if err := json.Unmarshal(raw, &lf); err != nil {
		return nil, fmt.Errorf("parse leases.json: %w", err)
	}
	var live []Lease
	for _, l := range lf.Leases {
		if !l.ExpiresAt.IsZero() && now.Before(l.ExpiresAt) {
			live = append(live, l)
		}
	}
	return live, nil
}

// AppendTelemetry appends a TelemetryEntry to telemetry.jsonl with rolling cap enforcement.
func (s *Store) AppendTelemetry(entry TelemetryEntry) error {
	return appendRollingJSONL(s.telemetryPath(), entry, rollingJSONLMaxCap)
}

// ReadTelemetry reads all entries from telemetry.jsonl.
func (s *Store) ReadTelemetry() ([]TelemetryEntry, error) {
	return readJSONL[TelemetryEntry](s.telemetryPath())
}

// AppendShadow appends a ShadowEntry to shadow.jsonl with rolling cap enforcement.
func (s *Store) AppendShadow(entry ShadowEntry) error {
	return appendRollingJSONL(s.shadowPath(), entry, rollingJSONLMaxCap)
}

// ReadShadow reads all entries from shadow.jsonl.
func (s *Store) ReadShadow() ([]ShadowEntry, error) {
	return readJSONL[ShadowEntry](s.shadowPath())
}

func atomicWriteFile(target string, data []byte) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func appendRollingJSONL(path string, v any, maxLines int) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(append(line, '\n'))
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}

	lines, err := readRawLines(path)
	if err != nil || len(lines) <= maxLines {
		return nil
	}
	trimmed := strings.Join(lines[len(lines)-maxLines:], "\n") + "\n"
	return atomicWriteFile(path, []byte(trimmed))
}

func readRawLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		if s := strings.TrimSpace(sc.Text()); s != "" {
			lines = append(lines, s)
		}
	}
	return lines, sc.Err()
}

func readJSONL[T any](path string) ([]T, error) {
	lines, err := readRawLines(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]T, 0, len(lines))
	for _, line := range lines {
		var item T
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}
