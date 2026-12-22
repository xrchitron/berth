package gate

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/store"
)

// ErrWaiterNotFound indicates that no currently queued waiter matched a queue override selector.
var ErrWaiterNotFound = errors.New("no queued job")

// Mode distinguishes single-command execution holders from TTL-backed stack leases.
type Mode string

const (
	ModeExec    Mode = "exec"
	ModeAcquire Mode = "acquire"
)

// Priority orders queued jobs: interactive runs ahead of background.
type Priority string

const (
	PriorityInteractive Priority = "interactive"
	PriorityBackground  Priority = "background"
)

// Holder is an admitted job or active acquire lease.
type Holder struct {
	ID             uint64    `json:"id"`
	Token          uint64    `json:"token,omitempty"`
	Mode           Mode      `json:"mode"`
	Class          string    `json:"class,omitempty"`
	Label          string    `json:"label"`
	Key            string    `json:"key,omitempty"`
	EstimateMB     int       `json:"estimateMB"`
	CurrentMB      int       `json:"currentMB,omitempty"`
	PeakMB         int       `json:"peakMB,omitempty"`
	EstimateSource string    `json:"estimateSource,omitempty"`
	Priority       Priority  `json:"priority,omitempty"`
	Source         string    `json:"source,omitempty"`
	SessionID      string    `json:"sessionId,omitempty"`
	PID            int       `json:"pid,omitempty"`
	PIDStart       string    `json:"pidStart,omitempty"`
	Detached       bool      `json:"detached,omitempty"`
	Since          time.Time `json:"since"`
	ExpiresAt      time.Time `json:"expiresAt,omitempty"`
	InheritedFrom  string    `json:"inheritedFrom,omitempty"`
	Shadow         bool      `json:"shadow,omitempty"`
	Forced         bool      `json:"forced,omitempty"`
	AvgDurationMs  int64     `json:"avgDurationMs,omitempty"`
}

const settleBypassMarginMB = 4096

// IsNonBlocking reports whether the holder is a non-blocking stack lease or --class stack run.
// Non-blocking holders do not reserve scheduler memory budget, trigger settle windows, or block other jobs.
func (h Holder) IsNonBlocking() bool {
	return h.Mode == ModeAcquire || h.Class == config.ClassStack
}

// EffectiveMB returns the holder's upper-bound memory budget contribution in MB
// before settle adjustments. Shadow and non-blocking (stack/acquire) holders contribute 0;
// regular holders contribute max(EstimateMB, CurrentMB) so growing jobs cannot oversubscribe.
func (h Holder) EffectiveMB() int {
	if h.Shadow || h.IsNonBlocking() {
		return 0
	}
	if h.CurrentMB > h.EstimateMB {
		return h.CurrentMB
	}
	return h.EstimateMB
}

// EffectiveMBAt returns the holder's memory budget reservation in MB at now.
// Shadow and non-blocking (stack/acquire) holders contribute 0.
// During ramp-up (before settleDur elapses or before any live footprint sample is observed),
// blocking holders reserve max(EstimateMB, CurrentMB). Once settled with observed PeakMB > 0,
// phantom unmaterialized estimate above ceil(PeakMB * 1.10) is released while still ratcheting
// up whenever CurrentMB exceeds EstimateMB.
func (h Holder) EffectiveMBAt(now time.Time, settleDur time.Duration) int {
	if h.Shadow || h.IsNonBlocking() {
		return 0
	}
	return h.effectiveBlockingMBAt(now, settleDur)
}

func (h Holder) effectiveBlockingMBAt(now time.Time, settleDur time.Duration) int {
	peakMB := h.PeakMB
	if h.CurrentMB > peakMB {
		peakMB = h.CurrentMB
	}
	if settleDur <= 0 {
		settleDur = time.Duration(config.DefaultSettleSec) * time.Second
	}
	if peakMB > 0 && !h.Since.IsZero() && now.Sub(h.Since) >= settleDur {
		reservedMB := min(h.EstimateMB, settledPeakBufferMB(peakMB))
		return max(h.CurrentMB, reservedMB)
	}
	return max(h.EstimateMB, h.CurrentMB)
}

// settledPeakBufferMB returns ceil(peakMB * 1.10) using exact integer arithmetic
// so multiples of 10 (e.g. 100 -> 110, 500 -> 550, 3000 -> 3300) avoid IEEE-754 float noise.
func settledPeakBufferMB(peakMB int) int {
	return (peakMB*11 + 9) / 10
}

func reservationSettleDuration(settleSec int) time.Duration {
	if settleSec > 0 {
		return time.Duration(settleSec) * time.Second
	}
	return time.Duration(config.DefaultSettleSec) * time.Second
}

// Request represents an incoming exec/run or acquire admission request.
type Request struct {
	Token          uint64
	Mode           Mode
	Class          string
	Label          string
	Key            string
	EstimateMB     int
	EstimateSource string
	Priority       Priority
	Source         string
	SessionID      string
	PID            int
	PIDStart       string
	Detached       bool
	TTL            time.Duration
	AvgDurationMs  int64
	QueuedAt       time.Time
	PromoteSeq     uint64
}

// IsNonBlocking reports whether the request is a non-blocking stack lease or --class stack run.
func (r Request) IsNonBlocking() bool {
	return r.Mode == ModeAcquire || r.Class == config.ClassStack
}

// Decision is the result of evaluating a Request against the scheduler state.
type Decision struct {
	Token      uint64
	Granted    bool
	Holder     Holder
	Inherited  bool
	Renewed    bool
	Forced     bool
	Position   int
	Reason     string
	RetryAfter time.Duration
	ETASec     int
}

// WaiterSnapshot describes one queued request for status display.
type WaiterSnapshot struct {
	ID             uint64    `json:"id,omitempty"`
	Mode           Mode      `json:"mode,omitempty"`
	PID            int       `json:"pid,omitempty"`
	Position       int       `json:"position"`
	Label          string    `json:"label"`
	Priority       Priority  `json:"priority"`
	Promoted       bool      `json:"promoted,omitempty"`
	Source         string    `json:"source,omitempty"`
	EstimateMB     int       `json:"estimateMB"`
	EstimateSource string    `json:"estimateSource,omitempty"`
	QueuedAt       time.Time `json:"queuedAt"`
	Reason         string    `json:"reason"`
	ETASec         int       `json:"etaSec,omitempty"`
}

// Scheduler is a pure, deterministic state machine implementing Berth's admission rules.
// Concurrency protection is owned by the caller (e.g. daemon mutex).
type Scheduler struct {
	cfg            config.Config
	nextID         uint64
	nextPromoteSeq uint64
	holders        []*Holder
	queue          []Request
}

// NewScheduler creates a new Scheduler with the given configuration.
func NewScheduler(cfg config.Config) *Scheduler {
	return &Scheduler{
		cfg:    cfg,
		nextID: 1,
	}
}

// UpdateConfig hot-reloads scheduler parameters (budget, minFree, settle, poll).
func (s *Scheduler) UpdateConfig(cfg config.Config) {
	s.cfg = cfg
}

// Config returns the active scheduler configuration.
func (s *Scheduler) Config() config.Config {
	return s.cfg
}

// RestoreLeases loads persisted non-expired acquire leases on daemon startup.
func (s *Scheduler) RestoreLeases(leases []store.Lease, now time.Time) {
	for _, l := range leases {
		if !l.ExpiresAt.IsZero() && !now.Before(l.ExpiresAt) {
			continue
		}
		id := l.ID
		if id == 0 {
			id = s.nextID
		}
		if id >= s.nextID {
			s.nextID = id + 1
		}
		ownerPID := l.OwnerPID
		ownerPIDStart := l.OwnerPIDStart
		if l.Detached {
			ownerPID = 0
			ownerPIDStart = ""
		}
		s.holders = append(s.holders, &Holder{
			ID:             id,
			Mode:           ModeAcquire,
			Class:          config.ClassStack,
			Label:          l.Label,
			EstimateMB:     0,
			EstimateSource: "non-blocking",
			Source:         l.Source,
			SessionID:      l.SessionID,
			PID:            ownerPID,
			PIDStart:       ownerPIDStart,
			Detached:       l.Detached,
			Since:          l.Since,
			ExpiresAt:      l.ExpiresAt,
			Shadow:         l.Shadow,
			Forced:         l.Forced,
		})
	}
}

// RestoreExecHolder reloads a persisted exec holder in --no-daemon fallback mode.
func (s *Scheduler) RestoreExecHolder(h Holder) {
	if h.ID == 0 {
		h.ID = s.nextID
	}
	if h.ID >= s.nextID {
		s.nextID = h.ID + 1
	}
	copied := h
	if copied.CurrentMB > copied.PeakMB {
		copied.PeakMB = copied.CurrentMB
	}
	s.holders = append(s.holders, &copied)
}

// ExportLeases returns all currently live acquire leases for atomic persistence in leases.json.
func (s *Scheduler) ExportLeases(now time.Time) []store.Lease {
	s.PruneExpired(now)
	var out []store.Lease
	for _, h := range s.holders {
		if h.Mode != ModeAcquire {
			continue
		}
		ownerPID := h.PID
		ownerPIDStart := h.PIDStart
		if h.Detached {
			ownerPID = 0
			ownerPIDStart = ""
		}
		out = append(out, store.Lease{
			ID:            h.ID,
			Label:         h.Label,
			WeightMB:      h.EffectiveMB(),
			Source:        h.Source,
			SessionID:     h.SessionID,
			OwnerPID:      ownerPID,
			OwnerPIDStart: ownerPIDStart,
			Detached:      h.Detached,
			Since:         h.Since,
			ExpiresAt:     h.ExpiresAt,
			Shadow:        h.Shadow,
			Forced:        h.Forced,
		})
	}
	return out
}

// PruneExpired removes acquire leases whose TTL has elapsed. Returns true if any were removed.
func (s *Scheduler) PruneExpired(now time.Time) bool {
	removed := false
	kept := s.holders[:0]
	for _, h := range s.holders {
		if h.Mode == ModeAcquire && !h.ExpiresAt.IsZero() && !now.Before(h.ExpiresAt) {
			removed = true
			continue
		}
		kept = append(kept, h)
	}
	s.holders = kept
	return removed
}

// PruneDeadHolders removes exec holders and non-detached acquire leases (including shadow leases)
// whose tracked PID+startTime is no longer alive.
func (s *Scheduler) PruneDeadHolders(isAlive func(pid int, start string) bool) (deadExecs bool, deadLeases bool) {
	kept := s.holders[:0]
	for _, h := range s.holders {
		if h.PID > 0 && !(h.Mode == ModeAcquire && h.Detached) && !isAlive(h.PID, h.PIDStart) {
			if h.Mode == ModeAcquire {
				deadLeases = true
			} else {
				deadExecs = true
			}
			continue
		}
		kept = append(kept, h)
	}
	s.holders = kept
	return deadExecs, deadLeases
}

// PruneDeadExecHolders removes exec holders whose PID+startTime is no longer alive.
func (s *Scheduler) PruneDeadExecHolders(isAlive func(pid int, start string) bool) bool {
	removed := false
	kept := s.holders[:0]
	for _, h := range s.holders {
		if h.Mode == ModeExec && h.PID > 0 && !isAlive(h.PID, h.PIDStart) {
			removed = true
			continue
		}
		kept = append(kept, h)
	}
	s.holders = kept
	return removed
}

// TryAdmitOrEnqueue handles same-label acquire renewal and immediate non-blocking stack
// admission first, otherwise enqueues and evaluates head-of-line admission against budget,
// settle, pressure, free %, and CPU gates.
func (s *Scheduler) TryAdmitOrEnqueue(req Request, metrics platform.MemoryMetrics, now time.Time) Decision {
	s.PruneExpired(now)
	if req.Priority == "" {
		req.Priority = PriorityBackground
	}
	if req.QueuedAt.IsZero() {
		req.QueuedAt = now
	}

	// 1. Same-label acquire renews TTL and owner binding while keeping original Since.
	if req.Mode == ModeAcquire {
		if lease := s.matchingAcquireLease(req.Label); lease != nil {
			lease.ExpiresAt = now.Add(req.TTL)
			if req.SessionID != "" {
				lease.SessionID = req.SessionID
			}
			if req.Detached {
				lease.Detached = true
				lease.PID = 0
				lease.PIDStart = ""
			} else {
				lease.Detached = false
				lease.PID = req.PID
				lease.PIDStart = req.PIDStart
			}
			return Decision{
				Token:   req.Token,
				Granted: true,
				Holder:  *lease,
				Renewed: true,
			}
		}
	}

	// 2. Non-blocking requests (stack leases and --class stack runs) admit immediately
	// without entering the queue or waiting on admission gates.
	if req.IsNonBlocking() {
		h := s.addHolder(req, now, "")
		return Decision{
			Token:   req.Token,
			Granted: true,
			Holder:  h,
		}
	}

	// 3. Insert into priority queue: interactive > background, then FIFO by QueuedAt / Token.
	s.enqueue(req)

	// 4. Head-of-line evaluation: only the front waiter can be admitted so large jobs never starve.
	if len(s.queue) > 0 && s.queue[0].Token == req.Token {
		ok, reason, retry := s.canAdmit(req, metrics, now)
		if ok {
			s.queue = s.queue[1:]
			h := s.addHolder(req, now, "")
			return Decision{
				Token:   req.Token,
				Granted: true,
				Holder:  h,
			}
		}
		return Decision{
			Token:      req.Token,
			Granted:    false,
			Position:   1,
			Reason:     reason,
			RetryAfter: retry,
			ETASec:     s.estimateWaitETA(now, retry),
		}
	}

	pos, reason, retry := s.waiterStatus(req.Token, metrics, now)
	return Decision{
		Token:      req.Token,
		Granted:    false,
		Position:   pos,
		Reason:     reason,
		RetryAfter: retry,
		ETASec:     s.estimateWaitETA(now, retry),
	}
}

// EvaluateQueue attempts to admit queued requests from the head of the queue.
func (s *Scheduler) EvaluateQueue(metrics platform.MemoryMetrics, now time.Time) []Decision {
	s.PruneExpired(now)
	var granted []Decision
	for len(s.queue) > 0 {
		head := s.queue[0]
		ok, _, _ := s.canAdmit(head, metrics, now)
		if !ok {
			break
		}
		s.queue = s.queue[1:]
		h := s.addHolder(head, now, "")
		granted = append(granted, Decision{
			Token:   head.Token,
			Granted: true,
			Holder:  h,
		})
	}
	return granted
}

// SimulateAdmit evaluates whether req would be admitted right now without mutating scheduler state
// (used by Shadow Mode observe_query). Non-blocking requests always admit immediately; blocking
// requests are evaluated against blocking holders using the same rules as live scheduling.
func (s *Scheduler) SimulateAdmit(req Request, metrics platform.MemoryMetrics, now time.Time) (wouldAdmit bool, reason string) {
	s.PruneExpired(now)
	if req.IsNonBlocking() {
		return true, ""
	}
	if len(s.queue) > 0 {
		head := s.queue[0]
		if head.PromoteSeq > 0 || priorityRank(req.Priority) <= priorityRank(head.Priority) {
			return false, fmt.Sprintf("queued behind \"%s\"", head.Label)
		}
	}
	ok, why, _ := s.canAdmitWithShadow(req, metrics, now, true)
	return ok, why
}

// UpsertShadowLease records or renews a shadow stack lease (marked Shadow=true) so shadow
// stack lifecycles remain visible without interfering with live scheduled jobs.
func (s *Scheduler) UpsertShadowLease(req Request, now time.Time) Holder {
	s.PruneExpired(now)
	for _, h := range s.holders {
		if h.Mode == ModeAcquire && h.Shadow && h.Label == req.Label {
			h.ExpiresAt = now.Add(req.TTL)
			if req.SessionID != "" {
				h.SessionID = req.SessionID
			}
			if req.Detached {
				h.Detached = true
				h.PID = 0
				h.PIDStart = ""
			} else {
				h.Detached = false
				h.PID = req.PID
				h.PIDStart = req.PIDStart
			}
			return *h
		}
	}
	id := s.nextID
	s.nextID++
	pid := req.PID
	pidStart := req.PIDStart
	if req.Detached {
		pid = 0
		pidStart = ""
	}
	h := &Holder{
		ID:             id,
		Mode:           ModeAcquire,
		Class:          config.ClassStack,
		Label:          req.Label,
		EstimateMB:     0,
		EstimateSource: "non-blocking",
		Source:         req.Source,
		SessionID:      req.SessionID,
		PID:            pid,
		PIDStart:       pidStart,
		Detached:       req.Detached,
		Since:          now,
		ExpiresAt:      now.Add(req.TTL),
		Shadow:         true,
	}
	s.holders = append(s.holders, h)
	return *h
}

// ReleaseShadowLease removes shadow acquire leases matching label.
func (s *Scheduler) ReleaseShadowLease(label string, now time.Time) bool {
	s.PruneExpired(now)
	released := false
	kept := s.holders[:0]
	for _, h := range s.holders {
		if h.Mode == ModeAcquire && h.Shadow && h.Label == label {
			released = true
			continue
		}
		kept = append(kept, h)
	}
	s.holders = kept
	return released
}

// UpdateUsage updates the live observed physical footprint and peak of an active holder.
func (s *Scheduler) UpdateUsage(holderID uint64, currentMB int) {
	for _, h := range s.holders {
		if h.ID == holderID {
			h.CurrentMB = currentMB
			if currentMB > h.PeakMB {
				h.PeakMB = currentMB
			}
			return
		}
	}
}

// ReleaseHolder removes a holder by ID. Returns true if it existed.
func (s *Scheduler) ReleaseHolder(holderID uint64) bool {
	for i, h := range s.holders {
		if h.ID == holderID {
			s.holders = append(s.holders[:i], s.holders[i+1:]...)
			return true
		}
	}
	return false
}

// ReleaseLeaseByLabel removes all live acquire leases matching label.
// If not found, remainingSummary describes any other live holders (empty if nothing is held).
func (s *Scheduler) ReleaseLeaseByLabel(label string, now time.Time) (released bool, remainingSummary string) {
	s.PruneExpired(now)
	var others []string
	settleDur := reservationSettleDuration(s.cfg.SettleSec)
	kept := s.holders[:0]
	for _, h := range s.holders {
		if h.Mode == ModeAcquire && !h.Shadow && h.Label == label {
			released = true
			continue
		}
		kept = append(kept, h)
		if !h.Shadow {
			others = append(others, describeHolderWithSettle(*h, now, settleDur))
		}
	}
	s.holders = kept
	return released, strings.Join(others, ", ")
}

// RemoveWaiter removes a queued request by token (e.g. client timeout or disconnect).
func (s *Scheduler) RemoveWaiter(token uint64) bool {
	for i, w := range s.queue {
		if w.Token == token {
			s.queue = append(s.queue[:i], s.queue[i+1:]...)
			return true
		}
	}
	return false
}

// ResolveWaiter atomically resolves a queued waiter by explicit ID, explicit label, or
// positional target (positive integer matching a queued token, otherwise label match).
// Label matching tries exact match first, then unique case-sensitive prefix, then unique
// case-insensitive prefix; ambiguous matches return an error listing all candidates.
func (s *Scheduler) ResolveWaiter(id uint64, label, target string) (Request, error) {
	if id > 0 {
		for _, w := range s.queue {
			if w.Token == id {
				return w, nil
			}
		}
		return Request{}, fmt.Errorf("%w with id %d%s", ErrWaiterNotFound, id, s.formatQueuedHint())
	}

	if label != "" {
		return s.resolveWaiterByLabel(label)
	}

	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return Request{}, fmt.Errorf("target job id or label is required")
	}

	if parsed, err := strconv.ParseUint(trimmed, 10, 64); err == nil && parsed > 0 {
		for _, w := range s.queue {
			if w.Token == parsed {
				return w, nil
			}
		}
		// Fall through to label resolution in case a job's label is numeric or starts with digits.
		if req, lerr := s.resolveWaiterByLabel(trimmed); lerr == nil {
			return req, nil
		} else if !errors.Is(lerr, ErrWaiterNotFound) {
			return Request{}, lerr
		}
		return Request{}, fmt.Errorf("%w with id %d%s", ErrWaiterNotFound, parsed, s.formatQueuedHint())
	}

	return s.resolveWaiterByLabel(trimmed)
}

func (s *Scheduler) resolveWaiterByLabel(query string) (Request, error) {
	if len(s.queue) == 0 {
		return Request{}, fmt.Errorf("%w matching %q (queue is empty)", ErrWaiterNotFound, query)
	}

	type candidate struct {
		pos int
		req Request
	}

	collect := func(pred func(Request) bool) []candidate {
		var out []candidate
		for i, w := range s.queue {
			if pred(w) {
				out = append(out, candidate{pos: i + 1, req: w})
			}
		}
		return out
	}

	formatAmbiguous := func(matches []candidate) error {
		parts := make([]string, len(matches))
		for i, m := range matches {
			parts[i] = fmt.Sprintf("[id:%d] #%d %q", m.req.Token, m.pos, m.req.Label)
		}
		return fmt.Errorf("ambiguous queued job %q matches %d jobs: %s (specify --id <N>)",
			query, len(matches), strings.Join(parts, ", "))
	}

	// 1. Exact label match.
	if matches := collect(func(w Request) bool { return w.Label == query }); len(matches) == 1 {
		return matches[0].req, nil
	} else if len(matches) > 1 {
		return Request{}, formatAmbiguous(matches)
	}

	// 2. Case-sensitive prefix match.
	if matches := collect(func(w Request) bool { return strings.HasPrefix(w.Label, query) }); len(matches) == 1 {
		return matches[0].req, nil
	} else if len(matches) > 1 {
		return Request{}, formatAmbiguous(matches)
	}

	// 3. Case-insensitive prefix match.
	lowerQuery := strings.ToLower(query)
	if matches := collect(func(w Request) bool { return strings.HasPrefix(strings.ToLower(w.Label), lowerQuery) }); len(matches) == 1 {
		return matches[0].req, nil
	} else if len(matches) > 1 {
		return Request{}, formatAmbiguous(matches)
	}

	return Request{}, fmt.Errorf("%w matching %q%s", ErrWaiterNotFound, query, s.formatQueuedHint())
}

// ResolveActiveHolder resolves a currently running non-shadow exec holder by waiter token ID
// (strictly matching Token > 0, never Holder.ID, so diverged counters or restored leases
// with Token == 0 cannot collide) or by exact/prefix label match. ModeAcquire stack leases
// are never running queue jobs and are excluded.
func (s *Scheduler) ResolveActiveHolder(id uint64, label, target string) (Holder, bool, error) {
	if id > 0 {
		for _, h := range s.holders {
			if h.Shadow || h.Mode != ModeExec || h.Token == 0 {
				continue
			}
			if h.Token == id {
				return *h, true, nil
			}
		}
		return Holder{}, false, nil
	}

	if label != "" {
		return s.resolveActiveHolderByLabel(label)
	}

	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return Holder{}, false, nil
	}

	if parsed, err := strconv.ParseUint(trimmed, 10, 64); err == nil && parsed > 0 {
		for _, h := range s.holders {
			if h.Shadow || h.Mode != ModeExec || h.Token == 0 {
				continue
			}
			if h.Token == parsed {
				return *h, true, nil
			}
		}
		// Fall through to label resolution in case a running job's label is numeric or starts with digits.
		return s.resolveActiveHolderByLabel(trimmed)
	}

	return s.resolveActiveHolderByLabel(trimmed)
}

func (s *Scheduler) resolveActiveHolderByLabel(query string) (Holder, bool, error) {
	collect := func(pred func(*Holder) bool) []*Holder {
		var out []*Holder
		for _, h := range s.holders {
			if h.Shadow || h.Mode != ModeExec {
				continue
			}
			if pred(h) {
				out = append(out, h)
			}
		}
		return out
	}

	formatAmbiguous := func(matches []*Holder) error {
		parts := make([]string, len(matches))
		for i, h := range matches {
			if h.Token > 0 {
				parts[i] = fmt.Sprintf("[id:%d] %q", h.Token, h.Label)
			} else {
				parts[i] = fmt.Sprintf("[holder:%d] %q", h.ID, h.Label)
			}
		}
		return fmt.Errorf("ambiguous running job %q matches %d active jobs: %s (specify --id <N>)",
			query, len(matches), strings.Join(parts, ", "))
	}

	// 1. Exact label match.
	if matches := collect(func(h *Holder) bool { return h.Label == query }); len(matches) == 1 {
		return *matches[0], true, nil
	} else if len(matches) > 1 {
		return Holder{}, false, formatAmbiguous(matches)
	}

	// 2. Case-sensitive prefix match.
	if matches := collect(func(h *Holder) bool { return strings.HasPrefix(h.Label, query) }); len(matches) == 1 {
		return *matches[0], true, nil
	} else if len(matches) > 1 {
		return Holder{}, false, formatAmbiguous(matches)
	}

	// 3. Case-insensitive prefix match.
	lowerQuery := strings.ToLower(query)
	if matches := collect(func(h *Holder) bool { return strings.HasPrefix(strings.ToLower(h.Label), lowerQuery) }); len(matches) == 1 {
		return *matches[0], true, nil
	} else if len(matches) > 1 {
		return Holder{}, false, formatAmbiguous(matches)
	}

	return Holder{}, false, nil
}

func (s *Scheduler) formatQueuedHint() string {
	if len(s.queue) == 0 {
		return " (queue is empty)"
	}
	parts := make([]string, len(s.queue))
	for i, w := range s.queue {
		parts[i] = fmt.Sprintf("[id:%d] #%d %q", w.Token, i+1, w.Label)
	}
	return fmt.Sprintf(" (queued: %s)", strings.Join(parts, ", "))
}

// PromoteWaiter moves the queued request identified by token to the front of the queue (LIFO
// among promoted requests) without changing its Priority or bypassing admission gates.
// Promoting a waiter that is already promoted at #1 is idempotent.
func (s *Scheduler) PromoteWaiter(token uint64) (pos int, label string, ok bool) {
	idx := -1
	for i, w := range s.queue {
		if w.Token == token {
			idx = i
			break
		}
	}
	if idx < 0 {
		return 0, "", false
	}
	label = s.queue[idx].Label
	if idx == 0 && s.queue[0].PromoteSeq > 0 {
		return 1, label, true
	}
	s.nextPromoteSeq++
	s.queue[idx].PromoteSeq = s.nextPromoteSeq
	s.sortQueue()
	for i, w := range s.queue {
		if w.Token == token {
			return i + 1, label, true
		}
	}
	return 1, label, true
}

// ForceAdmitWaiter removes the queued request identified by token from any position in the queue
// and admits it immediately as an active holder, bypassing all admission gates while preserving
// its Priority and normal EffectiveMB() accounting.
func (s *Scheduler) ForceAdmitWaiter(token uint64, now time.Time) (Decision, bool) {
	s.PruneExpired(now)
	idx := -1
	for i, w := range s.queue {
		if w.Token == token {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Decision{}, false
	}
	w := s.queue[idx]
	s.queue = append(s.queue[:idx], s.queue[idx+1:]...)

	h := s.addHolder(w, now, "")
	s.holders[len(s.holders)-1].Forced = true
	h.Forced = true

	return Decision{
		Token:   w.Token,
		Granted: true,
		Holder:  h,
		Forced:  true,
	}, true
}

// HeldMB returns the total effective MB held by blocking, non-shadow holders right now.
func (s *Scheduler) HeldMB() int {
	return s.HeldMBAt(time.Now().UTC())
}

// HeldMBAt returns the total effective MB held by blocking, non-shadow holders at now.
func (s *Scheduler) HeldMBAt(now time.Time) int {
	settleDur := reservationSettleDuration(s.cfg.SettleSec)
	total := 0
	for _, h := range s.holders {
		total += h.EffectiveMBAt(now, settleDur)
	}
	return total
}

// EffectiveBudgetMB returns the active shared memory budget in MB for the given host metrics.
// When dynamic budgeting is active (the default unless budgetGB / BERTH_BUDGET_GB is pinned)
// and total host RAM is known, the budget tracks berthLiveMB + round(max(0, freeMB - floorMB) * elasticity)
// clamped to [12.5% RAM, 65% RAM]. Otherwise it returns the static BudgetMB.
func (s *Scheduler) EffectiveBudgetMB(metrics platform.MemoryMetrics) int {
	effCfg := s.cfg.WithResolvedDefaults(metrics.EffectiveTotalBytes())
	return s.effectiveBudgetMB(effCfg, metrics, false)
}

func (s *Scheduler) effectiveBudgetMB(effCfg config.Config, metrics platform.MemoryMetrics, includeShadow bool) int {
	if !effCfg.DynamicBudget || effCfg.BudgetExplicit {
		return effCfg.BudgetMB()
	}
	totalMB := metrics.EffectiveTotalMB()
	if totalMB <= 0 {
		return effCfg.BudgetMB()
	}

	freePct := metrics.FreePct
	if freePct < 0 {
		freePct = 0
	} else if freePct > 100 {
		freePct = 100
	}
	freeMB := (totalMB * freePct) / 100
	floorMB := (totalMB * effCfg.MinFreePct) / 100

	berthLiveMB := 0
	for _, h := range s.holders {
		if h.IsNonBlocking() {
			continue
		}
		if h.Shadow && !includeShadow {
			continue
		}
		if h.CurrentMB > 0 {
			berthLiveMB += h.CurrentMB
		}
	}

	headroomMB := freeMB - floorMB
	if headroomMB < 0 {
		headroomMB = 0
	}
	elasticity := effCfg.HeadroomElasticity
	if elasticity <= 0 {
		elasticity = 1.0
	}
	rawBudgetMB := berthLiveMB + int(math.Round(float64(headroomMB)*elasticity))

	minBudgetMB := int(math.Round(float64(totalMB) * 0.125))
	maxBudgetMB := int(math.Round(float64(totalMB) * 0.65))
	if rawBudgetMB < minBudgetMB {
		return minBudgetMB
	}
	if rawBudgetMB > maxBudgetMB {
		return maxBudgetMB
	}
	return rawBudgetMB
}

// Holders returns a snapshot slice of all active holders.
func (s *Scheduler) Holders() []Holder {
	out := make([]Holder, len(s.holders))
	for i, h := range s.holders {
		out[i] = *h
	}
	return out
}

// ActiveExecCount returns the count of active exec holders (including inherited execs).
func (s *Scheduler) ActiveExecCount() int {
	n := 0
	for _, h := range s.holders {
		if h.Mode == ModeExec {
			n++
		}
	}
	return n
}

// Waiters returns a snapshot of the priority queue with live reasons.
func (s *Scheduler) Waiters(metrics platform.MemoryMetrics, now time.Time) []WaiterSnapshot {
	if len(s.queue) == 0 {
		return nil
	}
	_, headReason, headRetry := s.canAdmit(s.queue[0], metrics, now)
	out := make([]WaiterSnapshot, len(s.queue))
	for i, w := range s.queue {
		reason := headReason
		if i > 0 {
			reason = fmt.Sprintf("queued behind #1 \"%s\" (%s)", s.queue[0].Label, headReason)
		}
		out[i] = WaiterSnapshot{
			ID:             w.Token,
			Mode:           w.Mode,
			PID:            w.PID,
			Position:       i + 1,
			Label:          w.Label,
			Priority:       w.Priority,
			Promoted:       w.PromoteSeq > 0,
			Source:         w.Source,
			EstimateMB:     w.EstimateMB,
			EstimateSource: w.EstimateSource,
			QueuedAt:       w.QueuedAt,
			Reason:         reason,
			ETASec:         s.estimateWaitETA(now, headRetry),
		}
	}
	return out
}

// WaiterStatus returns the current position, reason, and retry hint for a specific queued token.
func (s *Scheduler) WaiterStatus(token uint64, metrics platform.MemoryMetrics, now time.Time) (int, string, time.Duration) {
	return s.waiterStatus(token, metrics, now)
}

// LargestBackgroundExecHolder returns the background exec holder with the highest current/estimated footprint
// when at least 2 background exec jobs are running (for critical-pressure protection).
func (s *Scheduler) LargestBackgroundExecHolder() (Holder, bool) {
	var best *Holder
	bgCount := 0
	for _, h := range s.holders {
		if h.Mode != ModeExec || h.Priority == PriorityInteractive || h.Shadow {
			continue
		}
		bgCount++
		hFoot := h.CurrentMB
		if hFoot == 0 {
			hFoot = h.EstimateMB
		}
		if best == nil {
			best = h
			continue
		}
		bestFoot := best.CurrentMB
		if bestFoot == 0 {
			bestFoot = best.EstimateMB
		}
		if hFoot > bestFoot {
			best = h
		}
	}
	if bgCount < 2 || best == nil {
		return Holder{}, false
	}
	return *best, true
}

func (s *Scheduler) matchingAcquireLease(label string) *Holder {
	for _, h := range s.holders {
		if h.Mode != ModeAcquire || h.Shadow {
			continue
		}
		if h.Label == label {
			return h
		}
	}
	return nil
}

func (s *Scheduler) addHolder(req Request, now time.Time, inheritedFrom string) Holder {
	id := s.nextID
	s.nextID++
	pid := req.PID
	pidStart := req.PIDStart
	detached := req.Mode == ModeAcquire && req.Detached
	if detached {
		pid = 0
		pidStart = ""
	}
	h := &Holder{
		ID:             id,
		Token:          req.Token,
		Mode:           req.Mode,
		Class:          req.Class,
		Label:          req.Label,
		Key:            req.Key,
		EstimateMB:     req.EstimateMB,
		EstimateSource: req.EstimateSource,
		Priority:       req.Priority,
		Source:         req.Source,
		SessionID:      req.SessionID,
		PID:            pid,
		PIDStart:       pidStart,
		Detached:       detached,
		Since:          now,
		InheritedFrom:  inheritedFrom,
		AvgDurationMs:  req.AvgDurationMs,
	}
	if req.Mode == ModeAcquire {
		h.ExpiresAt = now.Add(req.TTL)
	}
	s.holders = append(s.holders, h)
	return *h
}

func (s *Scheduler) enqueue(req Request) {
	s.queue = append(s.queue, req)
	s.sortQueue()
}

func (s *Scheduler) sortQueue() {
	sort.SliceStable(s.queue, func(i, j int) bool {
		if s.queue[i].PromoteSeq != s.queue[j].PromoteSeq {
			return s.queue[i].PromoteSeq > s.queue[j].PromoteSeq
		}
		ri, rj := priorityRank(s.queue[i].Priority), priorityRank(s.queue[j].Priority)
		if ri != rj {
			return ri > rj
		}
		if !s.queue[i].QueuedAt.Equal(s.queue[j].QueuedAt) {
			return s.queue[i].QueuedAt.Before(s.queue[j].QueuedAt)
		}
		return s.queue[i].Token < s.queue[j].Token
	})
}

func priorityRank(p Priority) int {
	if p == PriorityInteractive {
		return 2
	}
	return 1
}

func (s *Scheduler) waiterStatus(token uint64, metrics platform.MemoryMetrics, now time.Time) (int, string, time.Duration) {
	if len(s.queue) == 0 {
		return 0, "", time.Duration(s.cfg.PollSec) * time.Second
	}
	_, headReason, headRetry := s.canAdmit(s.queue[0], metrics, now)
	for i, w := range s.queue {
		if w.Token == token {
			if i == 0 {
				return 1, headReason, headRetry
			}
			return i + 1, fmt.Sprintf("queued behind #1 \"%s\" (%s)", s.queue[0].Label, headReason), headRetry
		}
	}
	return 0, "", time.Duration(s.cfg.PollSec) * time.Second
}

func (s *Scheduler) canAdmit(req Request, metrics platform.MemoryMetrics, now time.Time) (bool, string, time.Duration) {
	return s.canAdmitWithShadow(req, metrics, now, false)
}

func (s *Scheduler) canAdmitWithShadow(req Request, metrics platform.MemoryMetrics, now time.Time, includeShadow bool) (bool, string, time.Duration) {
	poll := time.Duration(s.cfg.PollSec) * time.Second
	if poll <= 0 {
		poll = 60 * time.Second
	}

	effCfg := s.cfg.WithResolvedDefaults(metrics.EffectiveTotalBytes())
	resSettle := reservationSettleDuration(effCfg.SettleSec)

	var heldMB int
	var unmaterializedMB int
	var newest time.Time
	var heldDescs []string

	for _, h := range s.holders {
		if h.IsNonBlocking() {
			continue
		}
		if h.Shadow && !includeShadow {
			continue
		}
		weight := h.effectiveBlockingMBAt(now, resSettle)
		if weight > h.CurrentMB {
			unmaterializedMB += weight - h.CurrentMB
		}
		if h.Since.After(newest) {
			newest = h.Since
		}
		heldMB += weight
		heldDescs = append(heldDescs, describeHolderWithSettle(*h, now, resSettle))
	}

	// Case A: Lone-run exemption — only require non-critical pressure and free % >= minFreePct.
	// Warn pressure is informational only (a 16 GB macOS host routinely idles at warn).
	if len(heldDescs) == 0 {
		var reasons []string
		if metrics.Pressure == platform.PressureCritical {
			reasons = append(reasons, "memory pressure critical, need non-critical")
		}
		if metrics.FreePct < effCfg.MinFreePct {
			reasons = append(reasons, fmt.Sprintf("memory: %d%% free, need %d%%", metrics.FreePct, effCfg.MinFreePct))
		}
		if len(reasons) > 0 {
			return false, strings.Join(reasons, "; "), poll
		}
		return true, "", 0
	}

	// Case B: Concurrent admission — all gates must pass.
	heldList := strings.Join(heldDescs, ", ")
	budgetMB := s.effectiveBudgetMB(effCfg, metrics, includeShadow)

	// 1. Budget check (with live usage growth factored into heldMB).
	if heldMB+req.EstimateMB > budgetMB {
		return false, fmt.Sprintf("budget: %s of %s GB held by %s; need %s GB",
			config.FormatGB(heldMB), config.FormatGB(budgetMB), heldList, config.FormatGB(req.EstimateMB)), poll
	}

	// 2. Settle window after the most recent admission (bypassed only when the host has ample
	// real headroom above the safety floor after reserving all unmaterialized peak estimates,
	// pressure is non-critical, and CPU is not already saturated).
	settle := time.Duration(effCfg.SettleSec) * time.Second
	if settle > 0 {
		elapsed := now.Sub(newest)
		if elapsed < settle && !canBypassSettle(metrics, effCfg.MinFreePct, effCfg.MaxCPUPct, unmaterializedMB, req.EstimateMB) {
			rem := settle - elapsed
			return false, fmt.Sprintf("settle: last job started %ds ago, next start %ds after it",
				int(elapsed.Seconds()), effCfg.SettleSec), rem
		}
	}

	// 3. Non-critical kernel memory pressure (warn is informational only), 4. Free % >= minFreePct, and
	// 5. Lightweight CPU busy gate (concurrent background jobs only; lone-run and interactive exempt).
	var reasons []string
	if metrics.Pressure == platform.PressureCritical {
		reasons = append(reasons, fmt.Sprintf("memory pressure critical, need non-critical to start next to %s", heldList))
	}
	if metrics.FreePct < effCfg.MinFreePct {
		reasons = append(reasons, fmt.Sprintf("memory: %d%% free, need %d%%", metrics.FreePct, effCfg.MinFreePct))
	}
	if req.Priority != PriorityInteractive && effCfg.MaxCPUPct > 0 && metrics.CPUSupported && metrics.CPUPct > effCfg.MaxCPUPct {
		reasons = append(reasons, fmt.Sprintf("cpu: %d%% busy, need <= %d%%", metrics.CPUPct, effCfg.MaxCPUPct))
	}
	if len(reasons) > 0 {
		return false, strings.Join(reasons, "; "), poll
	}
	return true, "", 0
}

func canBypassSettle(metrics platform.MemoryMetrics, minFreePct, maxCPUPct, unmaterializedMB, reqEstMB int) bool {
	totalMB := metrics.EffectiveTotalMB()
	if totalMB <= 0 || metrics.Pressure == platform.PressureCritical {
		return false
	}
	if maxCPUPct > 0 && metrics.CPUSupported && metrics.CPUPct > maxCPUPct {
		return false
	}
	freeMB := (totalMB * metrics.FreePct) / 100
	floorMB := (totalMB * minFreePct) / 100
	return freeMB-unmaterializedMB-reqEstMB >= floorMB+settleBypassMarginMB
}

func (s *Scheduler) estimateWaitETA(now time.Time, retry time.Duration) int {
	if retry > 0 && retry < 60*time.Second {
		return int(retry.Seconds())
	}
	var bestRem int64
	for _, h := range s.holders {
		if h.Mode != ModeExec || h.IsNonBlocking() || h.Shadow || h.AvgDurationMs <= 0 {
			continue
		}
		elapsed := now.Sub(h.Since).Milliseconds()
		rem := h.AvgDurationMs - elapsed
		if rem > 0 && (bestRem == 0 || rem < bestRem) {
			bestRem = rem
		}
	}
	if bestRem > 0 {
		return int(bestRem / 1000)
	}
	return 0
}

func describeHolderWithSettle(h Holder, now time.Time, settleDur time.Duration) string {
	age := FormatDurationShort(now.Sub(h.Since))
	if h.Mode == ModeAcquire {
		rem := FormatDurationShort(h.ExpiresAt.Sub(now))
		return fmt.Sprintf("\"%s\" (acquire, non-blocking, held %s, expires in %s)", h.Label, age, rem)
	}
	if h.IsNonBlocking() {
		return fmt.Sprintf("\"%s\" (non-blocking, exec pid %d, running %s)", h.Label, h.PID, age)
	}
	weightMB := h.effectiveBlockingMBAt(now, settleDur)
	weight := config.FormatGB(weightMB)
	return fmt.Sprintf("\"%s\" (%s GB, exec pid %d, running %s)", h.Label, weight, h.PID, age)
}

// FormatDurationShort formats a duration matching heavy-run style (e.g. "45s", "12m", "1h30m").
func FormatDurationShort(d time.Duration) string {
	secs := int(d.Seconds())
	if secs < 0 {
		secs = 0
	}
	if secs >= 3600 {
		return fmt.Sprintf("%dh%dm", secs/3600, (secs%3600)/60)
	}
	if secs >= 60 {
		return fmt.Sprintf("%dm", secs/60)
	}
	return fmt.Sprintf("%ds", secs)
}
