package daemon

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/store"
	"github.com/xrchitron/berth/internal/version"
)

const (
	maxUnixSocketPathLen       = 100
	fullLivenessVerifyInterval = 30 * time.Second
	maxTerminalHistory         = 256
)

// SocketPath returns the Unix domain socket path for homeDir.
// macOS limits sockaddr_un.sun_path to 104 bytes (Linux 108); when $BERTH_HOME/berth.sock
// exceeds 100 bytes, it falls back to a deterministic per-homeDir path in the temp dir.
func SocketPath(homeDir string) string {
	direct := filepath.Join(homeDir, "berth.sock")
	if len(direct) <= maxUnixSocketPathLen {
		return direct
	}
	abs := homeDir
	if a, err := filepath.Abs(homeDir); err == nil {
		abs = a
	}
	sum := sha256.Sum256([]byte(abs))
	name := "berth-" + hex.EncodeToString(sum[:8]) + ".sock"
	cand := filepath.Join(os.TempDir(), name)
	if len(cand) <= maxUnixSocketPathLen {
		return cand
	}
	return filepath.Join("/tmp", name)
}

// ServerOptions configures a daemon Server instance.
type ServerOptions struct {
	Config      config.Config
	IdleTimeout time.Duration
	TickEvery   time.Duration
	ReadMetrics func() (platform.MemoryMetrics, error)
	Version     string
}

type connWriter struct {
	mu   sync.Mutex
	conn net.Conn
}

func (w *connWriter) Send(msg ServerMsg) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = w.conn.Write(append(data, '\n'))
	return err
}

type activeHolderMeta struct {
	token           uint64
	writer          *connWriter
	est             store.EstimateResult
	class           string
	policy          string
	label           string
	key             string
	normCmd         string
	inherited       bool
	forced          bool
	pressureAtStart platform.PressureLevel
	stopSent        bool
}

type terminalJobRecord struct {
	token      uint64
	holderID   uint64
	label      string
	state      string // "completed" or "canceled"
	outcome    string
	finishedAt time.Time
}

type waiterState struct {
	token           uint64
	writer          *connWriter
	req             gate.Request
	est             store.EstimateResult
	class           string
	policy          string
	normCmd         string
	pressureAtStart platform.PressureLevel
	lastPos         int
	lastReason      string
}

// Server is the single machine-wide on-demand Unix socket scheduler daemon.
type Server struct {
	homeDir     string
	sockPath    string
	version     string
	idleTimeout time.Duration
	tickEvery   time.Duration
	readMetrics func() (platform.MemoryMetrics, error)

	lock     *platform.FileLock
	listener net.Listener
	store    *store.Store

	mu             sync.Mutex
	cfg            config.Config
	cfgModTime     time.Time
	scheduler      *gate.Scheduler
	cachedMetrics  platform.MemoryMetrics
	nextToken      uint64
	activeConns    int
	lastActive     time.Time
	retiring       bool
	retireWhenIdle bool
	sockRemoved    bool
	lockClosed     bool
	cleanupOnce    sync.Once
	waiters         map[uint64]*waiterState
	holdersMeta     map[uint64]*activeHolderMeta
	terminalHistory []terminalJobRecord
	lastFullPrune   time.Time
	criticalSince  time.Time
	shutdownCancel context.CancelFunc
}

// NewServer acquires daemon.lock, loads persisted samples/leases, and binds berth.sock (0600).
func NewServer(opts ServerOptions) (*Server, error) {
	home := opts.Config.HomeDir
	if home == "" {
		var err error
		home, err = platform.DefaultHomeDir()
		if err != nil {
			return nil, err
		}
		opts.Config.HomeDir = home
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, fmt.Errorf("create home dir: %w", err)
	}

	lockPath := filepath.Join(home, "daemon.lock")
	fl, err := platform.OpenFileLock(lockPath)
	if err != nil {
		return nil, fmt.Errorf("open daemon lock: %w", err)
	}
	locked, err := fl.TryLock()
	if err != nil {
		_ = fl.Close()
		return nil, fmt.Errorf("lock daemon.lock: %w", err)
	}
	if !locked {
		_ = fl.Close()
		return nil, errors.New("another berth daemon is already running")
	}

	st, err := store.Open(home, opts.Config.SampleKeep, opts.Config.SampleDecayDays)
	if err != nil {
		_ = fl.Close()
		return nil, err
	}

	sockPath := SocketPath(home)
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		_ = fl.Close()
		return nil, fmt.Errorf("listen %s: %w", sockPath, err)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		_ = fl.Close()
		return nil, fmt.Errorf("chmod %s: %w", sockPath, err)
	}

	idle := opts.IdleTimeout
	if idle <= 0 {
		idle = time.Duration(opts.Config.DaemonIdleSec) * time.Second
		if idle <= 0 {
			idle = 10 * time.Minute
		}
	}
	tick := opts.TickEvery
	if tick <= 0 {
		tick = time.Second
	}
	readMetrics := opts.ReadMetrics
	if readMetrics == nil {
		readMetrics = platform.ReadMemoryMetrics
	}
	ver := opts.Version
	if ver == "" {
		ver = version.Current()
	}

	now := time.Now().UTC()
	initialMetrics, _ := readMetrics()
	opts.Config = opts.Config.WithResolvedDefaults(initialMetrics.EffectiveTotalBytes())

	sched := gate.NewScheduler(opts.Config)
	if liveLeases, err := st.LoadLiveLeases(now); err == nil && len(liveLeases) > 0 {
		sched.RestoreLeases(liveLeases, now)
		if _, deadLeases := sched.PruneDeadHolders(platform.IsProcessAlive); deadLeases {
			_ = st.SaveLeases(sched.ExportLeases(now))
		}
	}

	var cfgMod time.Time
	if fi, err := os.Stat(filepath.Join(home, "config.json")); err == nil {
		cfgMod = fi.ModTime()
	}

	return &Server{
		homeDir:       home,
		sockPath:      sockPath,
		version:       ver,
		idleTimeout:   idle,
		tickEvery:     tick,
		readMetrics:   readMetrics,
		lock:          fl,
		listener:      ln,
		store:         st,
		cfg:           opts.Config,
		cfgModTime:    cfgMod,
		scheduler:     sched,
		cachedMetrics: initialMetrics,
		nextToken:     1,
		lastActive:    now,
		lastFullPrune: now,
		waiters:       make(map[uint64]*waiterState),
		holdersMeta:   make(map[uint64]*activeHolderMeta),
	}, nil
}

// Serve runs the accept and 1-second scheduling loops until ctx is canceled, retired, or idle.
func (s *Server) Serve(parentCtx context.Context) error {
	ctx, cancel := context.WithCancel(parentCtx)
	s.mu.Lock()
	s.shutdownCancel = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.cleanupEndpoint()
	}()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.tickLoop(ctx)
	}()

	go func() {
		<-ctx.Done()
		_ = s.listener.Close()
	}()

	for {
		conn, err := s.listener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}
			s.mu.Lock()
			ret := s.retiring
			s.mu.Unlock()
			if ret {
				break
			}
			continue
		}

		s.mu.Lock()
		if s.retiring {
			s.mu.Unlock()
			_ = conn.Close()
			continue
		}
		s.activeConns++
		s.lastActive = time.Now().UTC()
		s.mu.Unlock()

		wg.Add(1)
		go func(c net.Conn) {
			defer wg.Done()
			s.handleConn(c)
		}(conn)
	}

	// If retired while active exec holders remain, wait for them to complete before exiting.
	wg.Wait()
	return nil
}

func (s *Server) tickLoop(ctx context.Context) {
	ticker := time.NewTicker(s.tickEvery)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.onTick()
		}
	}
}

func (s *Server) onTick() {
	metrics, err := s.readMetrics()
	now := time.Now().UTC()

	s.mu.Lock()
	if err == nil {
		s.cachedMetrics = metrics
	}
	s.hotReloadConfigLocked()

	expiredLeases := s.scheduler.PruneExpired(now)
	isAlive := func(pid int, _ string) bool {
		return platform.IsProcessPIDAlive(pid)
	}
	if now.Sub(s.lastFullPrune) >= fullLivenessVerifyInterval {
		isAlive = platform.IsProcessAlive
		s.lastFullPrune = now
	}
	deadExecs, deadLeases := s.scheduler.PruneDeadHolders(isAlive)
	if expiredLeases || deadLeases {
		_ = s.store.SaveLeases(s.scheduler.ExportLeases(now))
	}
	if expiredLeases || deadExecs || deadLeases {
		s.cleanupOrphanedMetaLocked(now)
	}

	s.evaluateQueueLocked(now)
	s.notifyWaitersLocked(now)
	s.checkCriticalStopLocked(now)

	shouldExit := false
	if (s.retiring || s.retireWhenIdle) && s.scheduler.ActiveExecCount() == 0 && len(s.waiters) == 0 && s.activeConns == 0 {
		shouldExit = true
		s.retiring = true
	}
	if !shouldExit && s.scheduler.ActiveExecCount() == 0 && len(s.waiters) == 0 && s.activeConns == 0 {
		if now.Sub(s.lastActive) >= s.idleTimeout {
			shouldExit = true
			s.retiring = true
		}
	}
	cancel := s.shutdownCancel
	s.mu.Unlock()

	if shouldExit {
		s.cleanupEndpoint()
		if cancel != nil {
			cancel()
		}
	}
}

func (s *Server) hotReloadConfigLocked() {
	cfgPath := filepath.Join(s.homeDir, "config.json")
	fi, err := os.Stat(cfgPath)
	if err != nil {
		if os.IsNotExist(err) && !s.cfgModTime.IsZero() {
			s.cfgModTime = time.Time{}
			loaded, loadErr := config.LoadFromHome(s.homeDir, s.cachedMetrics.EffectiveTotalBytes())
			if loadErr == nil {
				s.cfg = loaded
				s.scheduler.UpdateConfig(loaded)
			}
		}
		return
	}
	if !fi.ModTime().After(s.cfgModTime) {
		return
	}
	loaded, err := config.LoadFromHome(s.homeDir, s.cachedMetrics.EffectiveTotalBytes())
	if err != nil {
		return
	}
	s.cfg = loaded
	s.cfgModTime = fi.ModTime()
	s.scheduler.UpdateConfig(loaded)
}

func (s *Server) handleConn(conn net.Conn) {
	writer := &connWriter{conn: conn}
	var ownedWaiterToken uint64
	var ownedExecHolderIDs []uint64

	defer func() {
		_ = conn.Close()
		now := time.Now().UTC()
		s.mu.Lock()
		if ownedWaiterToken != 0 {
			if w, ok := s.waiters[ownedWaiterToken]; ok && w.req.Mode == gate.ModeExec {
				s.recordTerminalLocked(terminalJobRecord{
					token:      ownedWaiterToken,
					label:      w.req.Label,
					state:      "canceled",
					finishedAt: now,
				})
			}
			s.scheduler.RemoveWaiter(ownedWaiterToken)
			delete(s.waiters, ownedWaiterToken)
		}
		releasedAny := false
		for _, hid := range ownedExecHolderIDs {
			if meta := s.holdersMeta[hid]; meta != nil && meta.token > 0 {
				s.recordTerminalLocked(terminalJobRecord{
					token:      meta.token,
					holderID:   hid,
					label:      meta.label,
					state:      "completed",
					outcome:    "disconnected",
					finishedAt: now,
				})
			}
			if s.scheduler.ReleaseHolder(hid) {
				releasedAny = true
			}
			delete(s.holdersMeta, hid)
		}
		// Also release any holder granted asynchronously to this connection via evaluateQueueLocked.
		for hid, meta := range s.holdersMeta {
			if meta.writer == writer {
				if meta.token > 0 {
					s.recordTerminalLocked(terminalJobRecord{
						token:      meta.token,
						holderID:   hid,
						label:      meta.label,
						state:      "completed",
						outcome:    "disconnected",
						finishedAt: now,
					})
				}
				if s.scheduler.ReleaseHolder(hid) {
					releasedAny = true
				}
				delete(s.holdersMeta, hid)
			}
		}
		if releasedAny {
			s.evaluateQueueLocked(now)
		}
		s.activeConns--
		s.lastActive = now
		shouldExit := (s.retiring || s.retireWhenIdle) &&
			s.scheduler.ActiveExecCount() == 0 &&
			len(s.waiters) == 0 &&
			s.activeConns == 0
		if shouldExit {
			s.retiring = true
		}
		cancel := s.shutdownCancel
		s.mu.Unlock()

		if shouldExit {
			s.cleanupEndpoint()
			if cancel != nil {
				cancel()
			}
		}
	}()

	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var msg ClientMsg
		if err := json.Unmarshal(line, &msg); err != nil {
			_ = writer.Send(ServerMsg{Type: "error", Version: s.version, Message: "invalid JSON request"})
			continue
		}

		s.mu.Lock()
		s.lastActive = time.Now().UTC()
		s.mu.Unlock()

		switch msg.Type {
		case "admit":
			token, holderID := s.handleAdmit(writer, msg)
			if token != 0 {
				ownedWaiterToken = token
			}
			if holderID != 0 {
				ownedExecHolderIDs = append(ownedExecHolderIDs, holderID)
			}
		case "usage":
			s.mu.Lock()
			s.scheduler.UpdateUsage(msg.ID, msg.CurrentMB)
			s.mu.Unlock()
		case "done":
			if s.handleDone(writer, msg) {
				return
			}
		case "release":
			s.handleRelease(writer, msg)
		case "queue_bump":
			s.handleQueueBump(writer, msg)
		case "queue_force":
			s.handleQueueForce(writer, msg)
		case "status":
			s.handleStatus(writer)
		case "stats":
			s.handleStats(writer, msg)
		case "reset_stats":
			s.handleResetStats(writer)
		case "observe_query":
			s.handleObserveQuery(writer, msg)
		case "observe_record":
			s.handleObserveRecord(writer, msg)
		case "shadow_acquire":
			s.handleShadowAcquire(writer, msg)
		case "shadow_release":
			s.handleShadowRelease(writer, msg)
		case "retire":
			if s.handleRetire(writer) {
				return
			}
		default:
			_ = writer.Send(ServerMsg{Type: "error", Version: s.version, Message: fmt.Sprintf("unknown message type %q", msg.Type)})
		}
	}
}

func (s *Server) handleAdmit(writer *connWriter, msg ClientMsg) (waiterToken uint64, execHolderID uint64) {
	// Refresh live metrics on admit so tests and CLI always see fresh free % / pressure.
	if m, err := s.readMetrics(); err == nil {
		s.mu.Lock()
		s.cachedMetrics = m
		s.mu.Unlock()
	}

	now := time.Now().UTC()
	mode := msg.Mode
	if mode == "" {
		mode = gate.ModeExec
	}
	priority := msg.Priority
	if priority == "" {
		priority = gate.PriorityBackground
	}

	s.mu.Lock()
	policy := msg.Policy
	if policy == "" {
		policy = s.cfg.Policy
	}

	var est store.EstimateResult
	if mode == gate.ModeAcquire {
		// Stack leases are non-blocking lifecycle/visibility registrations; they reserve 0 MB
		// of scheduler budget while still accepting --class/--gb flags for CLI compatibility.
		est = store.EstimateResult{
			EstimateMB: 0,
			Source:     "non-blocking",
		}
	} else {
		est = s.store.Estimate(store.EstimateRequest{
			Key:          msg.Key,
			Label:        msg.NormalizedCmd,
			Class:        msg.Class,
			ExplicitGB:   msg.ExplicitGB,
			Policy:       policy,
			MinSamples:   s.cfg.MinSamples,
			SafetyMargin: s.cfg.P90SafetyMargin,
		}, now)
	}

	token := s.nextToken
	s.nextToken++

	ttl := time.Duration(msg.TTLSec) * time.Second
	if mode == gate.ModeAcquire && ttl <= 0 {
		ttl = time.Duration(config.DefaultTTLSec) * time.Second
	}

	deadExecs, deadLeases := s.scheduler.PruneDeadHolders(platform.IsProcessAlive)
	if deadLeases {
		_ = s.store.SaveLeases(s.scheduler.ExportLeases(now))
	}
	if deadExecs || deadLeases {
		s.cleanupOrphanedMetaLocked(now)
		s.evaluateQueueLocked(now)
	}

	req := gate.Request{
		Token:          token,
		Mode:           mode,
		Class:          msg.Class,
		Label:          msg.Label,
		Key:            msg.Key,
		EstimateMB:     est.EstimateMB,
		EstimateSource: est.Source,
		Priority:       priority,
		Source:         msg.Source,
		SessionID:      msg.SessionID,
		PID:            msg.PID,
		PIDStart:       msg.PIDStart,
		Detached:       msg.Detached,
		TTL:            ttl,
		AvgDurationMs:  est.AvgDurationMs,
		QueuedAt:       now,
	}

	dec := s.scheduler.TryAdmitOrEnqueue(req, s.cachedMetrics, now)
	pressureNow := s.cachedMetrics.Pressure

	if dec.Granted {
		if mode == gate.ModeAcquire {
			_ = s.store.SaveLeases(s.scheduler.ExportLeases(now))
		} else {
			s.holdersMeta[dec.Holder.ID] = &activeHolderMeta{
				token:           token,
				writer:          writer,
				est:             est,
				class:           msg.Class,
				policy:          policy,
				label:           msg.Label,
				key:             msg.Key,
				normCmd:         msg.NormalizedCmd,
				inherited:       dec.Inherited,
				pressureAtStart: pressureNow,
			}
			execHolderID = dec.Holder.ID
		}
		var expPtr *time.Time
		if !dec.Holder.ExpiresAt.IsZero() {
			exp := dec.Holder.ExpiresAt
			expPtr = &exp
		}
		s.mu.Unlock()

		_ = writer.Send(ServerMsg{
			Type:           "grant",
			Version:        s.version,
			ID:             dec.Holder.ID,
			EstimateMB:     dec.Holder.EstimateMB,
			EstimateSource: est.Source,
			NonBlocking:    dec.Holder.IsNonBlocking(),
			Inherited:      dec.Inherited,
			InheritedFrom:  dec.Holder.InheritedFrom,
			Renewed:        dec.Renewed,
			ExpiresAt:      expPtr,
		})
		return 0, execHolderID
	}

	// Queued: register waiter and send initial wait message.
	s.waiters[token] = &waiterState{
		token:           token,
		writer:          writer,
		req:             req,
		est:             est,
		class:           msg.Class,
		policy:          policy,
		normCmd:         msg.NormalizedCmd,
		pressureAtStart: pressureNow,
		lastPos:         dec.Position,
		lastReason:      dec.Reason,
	}
	s.mu.Unlock()

	_ = writer.Send(ServerMsg{
		Type:           "wait",
		Version:        s.version,
		Position:       dec.Position,
		Reason:         dec.Reason,
		RetryAfterSec:  int(dec.RetryAfter.Seconds()),
		EstimateMB:     est.EstimateMB,
		EstimateSource: est.Source,
		ETASec:         dec.ETASec,
	})
	return token, 0
}

func (s *Server) handleDone(writer *connWriter, msg ClientMsg) bool {
	now := time.Now().UTC()
	s.mu.Lock()
	meta := s.holdersMeta[msg.ID]
	delete(s.holdersMeta, msg.ID)
	s.scheduler.ReleaseHolder(msg.ID)
	pressureEnd := s.cachedMetrics.Pressure

	if meta != nil {
		outcome := strings.TrimSpace(msg.Outcome)
		if outcome == "" {
			if msg.ExitCode == 0 {
				outcome = "ok"
			} else {
				outcome = fmt.Sprintf("exit %d", msg.ExitCode)
			}
		}
		if meta.token > 0 {
			s.recordTerminalLocked(terminalJobRecord{
				token:      meta.token,
				holderID:   msg.ID,
				label:      meta.label,
				state:      "completed",
				outcome:    outcome,
				finishedAt: now,
			})
		}
		if msg.PeakMB > 0 && meta.key != "" {
			if s.store.RecordSample(meta.key, meta.normCmd, store.Sample{
				Timestamp:  now,
				PeakMB:     msg.PeakMB,
				DurationMs: msg.DurationMs,
				Outcome:    msg.Outcome,
			}) {
				_ = s.store.SaveSamples()
			}
		}
		_ = s.store.AppendTelemetry(store.TelemetryEntry{
			Timestamp:         now,
			Label:             meta.label,
			Key:               meta.key,
			Class:             meta.class,
			Policy:            meta.policy,
			EstimateMB:        meta.est.EstimateMB,
			EstimateSource:    meta.est.Source,
			LearnedEstimateMB: meta.est.LearnedMB,
			StaticEstimateMB:  meta.est.StaticMB,
			PeakMB:            msg.PeakMB,
			WaitMs:            msg.WaitMs,
			DurationMs:        msg.DurationMs,
			ExitCode:          msg.ExitCode,
			Outcome:           msg.Outcome,
			Inherited:         meta.inherited,
			Forced:            meta.forced,
			PressureAtStart:   string(meta.pressureAtStart),
			PressureAtEnd:     string(pressureEnd),
		})
	}

	s.evaluateQueueLocked(now)
	closeAfterAck := (s.retiring || s.retireWhenIdle) && s.scheduler.ActiveExecCount() == 0 && len(s.waiters) == 0
	s.mu.Unlock()

	_ = writer.Send(ServerMsg{Type: "ok", Version: s.version})
	return closeAfterAck
}

func (s *Server) handleRelease(writer *connWriter, msg ClientMsg) {
	now := time.Now().UTC()
	s.mu.Lock()
	released, remaining := s.scheduler.ReleaseLeaseByLabel(msg.Label, now)
	if released {
		_ = s.store.SaveLeases(s.scheduler.ExportLeases(now))
		s.evaluateQueueLocked(now)
	}
	s.mu.Unlock()

	_ = writer.Send(ServerMsg{
		Type:      "release_resp",
		Version:   s.version,
		Released:  released,
		Remaining: remaining,
	})
}

func (s *Server) handleQueueBump(writer *connWriter, msg ClientMsg) {
	if m, err := s.readMetrics(); err == nil {
		s.mu.Lock()
		s.cachedMetrics = m
		s.mu.Unlock()
	}

	now := time.Now().UTC()
	s.mu.Lock()
	s.scheduler.PruneExpired(now)
	req, err := s.scheduler.ResolveWaiter(msg.ID, msg.Label, msg.Target)
	if err != nil {
		resp := s.handleMissingWaiterLocked(msg, err, now)
		s.mu.Unlock()
		_ = writer.Send(resp)
		return
	}
	pos, label, ok := s.scheduler.PromoteWaiter(req.Token)
	if !ok {
		s.mu.Unlock()
		_ = writer.Send(ServerMsg{Type: "error", Version: s.version, Message: fmt.Sprintf("queued job [id:%d] %q is no longer waiting", req.Token, req.Label)})
		return
	}
	committed := s.evaluateQueueLocked(now)
	s.notifyWaitersLocked(now)

	resp := ServerMsg{
		Type:     "queue_resp",
		Version:  s.version,
		ID:       req.Token,
		Label:    label,
		Position: pos,
		Message:  fmt.Sprintf("bumped %q [id:%d] to #%d", label, req.Token, pos),
	}
	for _, dec := range committed {
		if dec.Token == req.Token {
			resp.ID = dec.Holder.ID
			resp.Position = 0
			resp.Granted = true
			resp.Message = fmt.Sprintf("bumped %q and admitted immediately (holder id:%d)", label, dec.Holder.ID)
			break
		}
	}
	if !resp.Granted {
		if curPos, _, _ := s.scheduler.WaiterStatus(req.Token, s.cachedMetrics, now); curPos > 0 {
			resp.Position = curPos
			resp.Message = fmt.Sprintf("bumped %q [id:%d] to #%d", label, req.Token, curPos)
		}
	}
	s.mu.Unlock()

	_ = writer.Send(resp)
}

func (s *Server) handleQueueForce(writer *connWriter, msg ClientMsg) {
	if m, err := s.readMetrics(); err == nil {
		s.mu.Lock()
		s.cachedMetrics = m
		s.mu.Unlock()
	}

	now := time.Now().UTC()
	s.mu.Lock()
	s.scheduler.PruneExpired(now)
	req, err := s.scheduler.ResolveWaiter(msg.ID, msg.Label, msg.Target)
	if err != nil {
		resp := s.handleMissingWaiterLocked(msg, err, now)
		s.mu.Unlock()
		_ = writer.Send(resp)
		return
	}
	dec, ok := s.scheduler.ForceAdmitWaiter(req.Token, now)
	if !ok {
		s.mu.Unlock()
		_ = writer.Send(ServerMsg{Type: "error", Version: s.version, Message: fmt.Sprintf("queued job [id:%d] %q is no longer waiting", req.Token, req.Label)})
		return
	}
	committed, savedLeases := s.commitGrantLocked(dec, now)
	if !committed {
		s.notifyWaitersLocked(now)
		s.mu.Unlock()
		_ = writer.Send(ServerMsg{Type: "error", Version: s.version, Message: fmt.Sprintf("queued job [id:%d] %q disconnected before force-start", req.Token, req.Label)})
		return
	}
	if savedLeases {
		_ = s.store.SaveLeases(s.scheduler.ExportLeases(now))
	}
	s.notifyWaitersLocked(now)
	s.mu.Unlock()

	_ = writer.Send(ServerMsg{
		Type:    "queue_resp",
		Version: s.version,
		ID:      dec.Holder.ID,
		Label:   dec.Holder.Label,
		Granted: true,
		Forced:  true,
		Message: fmt.Sprintf("force-started %q (holder id:%d)", dec.Holder.Label, dec.Holder.ID),
	})
}

func (s *Server) handleStatus(writer *connWriter) {
	if m, err := s.readMetrics(); err == nil {
		s.mu.Lock()
		s.cachedMetrics = m
		s.mu.Unlock()
	}

	now := time.Now().UTC()
	s.mu.Lock()
	expiredLeases := s.scheduler.PruneExpired(now)
	deadExecs, deadLeases := s.scheduler.PruneDeadHolders(platform.IsProcessAlive)
	if expiredLeases || deadLeases {
		_ = s.store.SaveLeases(s.scheduler.ExportLeases(now))
	}
	if expiredLeases || deadExecs || deadLeases {
		s.cleanupOrphanedMetaLocked(now)
		s.evaluateQueueLocked(now)
	}
	holders := s.scheduler.Holders()
	heldMB := s.scheduler.HeldMBAt(now)
	budgetMB := s.scheduler.EffectiveBudgetMB(s.cachedMetrics)
	remMB := budgetMB - heldMB
	if remMB < 0 {
		remMB = 0
	}
	waiters := s.scheduler.Waiters(s.cachedMetrics, now)
	if waiters == nil {
		waiters = []gate.WaiterSnapshot{}
	}
	running := []HolderView{}
	leases := []LeaseView{}
	for _, h := range holders {
		if h.Mode == gate.ModeAcquire {
			expIn := int(h.ExpiresAt.Sub(now).Seconds())
			if expIn < 0 {
				expIn = 0
			}
			leases = append(leases, LeaseView{
				ID:           h.ID,
				Label:        h.Label,
				Source:       h.Source,
				WeightMB:     h.EffectiveMB(),
				SessionID:    h.SessionID,
				OwnerPID:     h.PID,
				Detached:     h.Detached,
				Since:        h.Since,
				ExpiresAt:    h.ExpiresAt,
				HeldSec:      int(now.Sub(h.Since).Seconds()),
				ExpiresInSec: expIn,
				Shadow:       h.Shadow,
				Forced:       h.Forced,
				NonBlocking:  h.IsNonBlocking(),
			})
		} else {
			running = append(running, HolderView{
				ID:             h.ID,
				Token:          h.Token,
				Label:          h.Label,
				Key:            h.Key,
				Source:         h.Source,
				Priority:       h.Priority,
				EstimateMB:     h.EstimateMB,
				CurrentMB:      h.CurrentMB,
				EstimateSource: h.EstimateSource,
				PID:            h.PID,
				Since:          h.Since,
				ElapsedSec:     int(now.Sub(h.Since).Seconds()),
				AvgDurationMs:  h.AvgDurationMs,
				InheritedFrom:  h.InheritedFrom,
				Forced:         h.Forced,
				NonBlocking:    h.IsNonBlocking(),
			})
		}
	}

	var cpuPctPtr *int
	if s.cachedMetrics.CPUSupported {
		v := s.cachedMetrics.CPUPct
		cpuPctPtr = &v
	}
	resp := &StatusResponse{
		DaemonVersion: s.version,
		DaemonPID:     os.Getpid(),
		Mode:          "daemon",
		Policy:        s.cfg.Policy,
		BudgetMB:      budgetMB,
		HeldMB:        heldMB,
		RemainingMB:   remMB,
		MinFreePct:    s.cfg.MinFreePct,
		SettleSec:     s.cfg.SettleSec,
		MaxCPUPct:     s.cfg.MaxCPUPct,
		CPUPct:        cpuPctPtr,
		CPUs:          s.cachedMetrics.CPUs,
		Memory:        s.cachedMetrics,
		Running:       running,
		Leases:        leases,
		Waiting:       waiters,
	}
	s.mu.Unlock()

	_ = writer.Send(ServerMsg{
		Type:    "status_resp",
		Version: s.version,
		Status:  resp,
	})
}

func (s *Server) handleStats(writer *connWriter, msg ClientMsg) {
	now := time.Now().UTC()
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()

	if msg.Reset {
		_ = s.store.ResetSamples()
	}
	stats := BuildStatsResponseWithLimit(cfg, s.store, time.Duration(msg.WindowSec)*time.Second, msg.Limit, now)
	_ = writer.Send(ServerMsg{
		Type:    "stats_resp",
		Version: s.version,
		Stats:   &stats,
	})
}

func (s *Server) handleResetStats(writer *connWriter) {
	if err := s.store.ResetSamples(); err != nil {
		_ = writer.Send(ServerMsg{Type: "error", Version: s.version, Message: err.Error()})
		return
	}
	_ = writer.Send(ServerMsg{Type: "ok", Version: s.version})
}

func (s *Server) handleObserveQuery(writer *connWriter, msg ClientMsg) {
	now := time.Now().UTC()
	s.mu.Lock()
	deadExecs, deadLeases := s.scheduler.PruneDeadHolders(func(pid int, _ string) bool {
		return platform.IsProcessPIDAlive(pid)
	})
	if deadLeases {
		_ = s.store.SaveLeases(s.scheduler.ExportLeases(now))
	}
	if deadExecs || deadLeases {
		s.cleanupOrphanedMetaLocked(now)
		s.evaluateQueueLocked(now)
	}
	est := s.store.Estimate(store.EstimateRequest{
		Key:          msg.Key,
		Label:        msg.NormalizedCmd,
		Class:        msg.Class,
		ExplicitGB:   msg.ExplicitGB,
		Policy:       s.cfg.Policy,
		MinSamples:   s.cfg.MinSamples,
		SafetyMargin: s.cfg.P90SafetyMargin,
	}, now)
	wouldAdmit, reason := s.scheduler.SimulateAdmit(gate.Request{
		Mode:       gate.ModeExec,
		Class:      msg.Class,
		Label:      msg.Label,
		Key:        msg.Key,
		EstimateMB: est.EstimateMB,
		Priority:   msg.Priority,
		SessionID:  msg.SessionID,
	}, s.cachedMetrics, now)
	s.mu.Unlock()

	_ = writer.Send(ServerMsg{
		Type:           "observe_resp",
		Version:        s.version,
		EstimateMB:     est.EstimateMB,
		EstimateSource: est.Source,
		WouldAdmit:     wouldAdmit,
		Reason:         reason,
	})
}

func (s *Server) handleObserveRecord(writer *connWriter, msg ClientMsg) {
	now := time.Now().UTC()
	s.mu.Lock()
	if msg.PeakMB > 0 && msg.Key != "" {
		if s.store.RecordSample(msg.Key, msg.NormalizedCmd, store.Sample{
			Timestamp:  now,
			PeakMB:     msg.PeakMB,
			DurationMs: msg.DurationMs,
			Outcome:    msg.Outcome,
		}) {
			_ = s.store.SaveSamples()
		}
	}
	if msg.ShadowEntry != nil {
		if msg.ShadowEntry.Timestamp.IsZero() {
			msg.ShadowEntry.Timestamp = now
		}
		_ = s.store.AppendShadow(*msg.ShadowEntry)
	}
	s.mu.Unlock()
	_ = writer.Send(ServerMsg{Type: "ok", Version: s.version})
}

func (s *Server) handleShadowAcquire(writer *connWriter, msg ClientMsg) {
	now := time.Now().UTC()
	ttl := time.Duration(msg.TTLSec) * time.Second
	if ttl <= 0 {
		ttl = time.Duration(config.DefaultTTLSec) * time.Second
	}
	s.mu.Lock()
	deadExecs, deadLeases := s.scheduler.PruneDeadHolders(func(pid int, _ string) bool {
		return platform.IsProcessPIDAlive(pid)
	})
	if deadExecs || deadLeases {
		s.cleanupOrphanedMetaLocked(now)
		s.evaluateQueueLocked(now)
	}
	s.scheduler.UpsertShadowLease(gate.Request{
		Mode:           gate.ModeAcquire,
		Class:          msg.Class,
		Label:          msg.Label,
		EstimateMB:     0,
		EstimateSource: "non-blocking",
		Source:         msg.Source,
		SessionID:      msg.SessionID,
		PID:            msg.PID,
		PIDStart:       msg.PIDStart,
		Detached:       msg.Detached,
		TTL:            ttl,
	}, now)
	_ = s.store.SaveLeases(s.scheduler.ExportLeases(now))
	s.mu.Unlock()
	_ = writer.Send(ServerMsg{Type: "ok", Version: s.version})
}

func (s *Server) handleShadowRelease(writer *connWriter, msg ClientMsg) {
	now := time.Now().UTC()
	s.mu.Lock()
	released := s.scheduler.ReleaseShadowLease(msg.Label, now)
	if released {
		_ = s.store.SaveLeases(s.scheduler.ExportLeases(now))
	}
	s.mu.Unlock()
	_ = writer.Send(ServerMsg{Type: "ok", Version: s.version, Released: released})
}

// cleanupEndpoint closes the listener, unlinks berth.sock once while daemon.lock is still held,
// and releases daemon.lock so a successor daemon never collides on daemon.lock or loses its socket.
func (s *Server) cleanupEndpoint() {
	s.cleanupOnce.Do(func() {
		_ = s.listener.Close()
		s.mu.Lock()
		if !s.sockRemoved {
			_ = os.Remove(s.sockPath)
			s.sockRemoved = true
		}
		if !s.lockClosed {
			_ = s.lock.Close()
			s.lockClosed = true
		}
		s.mu.Unlock()
	})
}

func (s *Server) handleRetire(writer *connWriter) bool {
	s.mu.Lock()
	if s.scheduler.ActiveExecCount() > 0 || len(s.waiters) > 0 {
		s.retireWhenIdle = true
		s.mu.Unlock()
		_ = writer.Send(ServerMsg{Type: "busy", Version: s.version})
		return false
	}
	s.retiring = true
	cancel := s.shutdownCancel
	s.mu.Unlock()

	_ = writer.Send(ServerMsg{Type: "ok", Version: s.version})
	s.cleanupEndpoint()
	if cancel != nil {
		cancel()
	}
	return true
}

func (s *Server) commitGrantLocked(dec gate.Decision, now time.Time) (committed bool, savedLeases bool) {
	w, ok := s.waiters[dec.Token]
	if !ok {
		// Waiter disconnected right as it was admitted; release immediately.
		s.scheduler.ReleaseHolder(dec.Holder.ID)
		return false, false
	}
	delete(s.waiters, dec.Token)

	if w.req.Mode == gate.ModeAcquire {
		savedLeases = true
	} else {
		s.holdersMeta[dec.Holder.ID] = &activeHolderMeta{
			token:           w.token,
			writer:          w.writer,
			est:             w.est,
			class:           w.class,
			policy:          w.policy,
			label:           w.req.Label,
			key:             w.req.Key,
			normCmd:         w.normCmd,
			forced:          dec.Forced,
			pressureAtStart: s.cachedMetrics.Pressure,
		}
	}

	var expPtr *time.Time
	if !dec.Holder.ExpiresAt.IsZero() {
		exp := dec.Holder.ExpiresAt
		expPtr = &exp
	}
	msg := ServerMsg{
		Type:           "grant",
		Version:        s.version,
		ID:             dec.Holder.ID,
		EstimateMB:     dec.Holder.EstimateMB,
		EstimateSource: w.est.Source,
		NonBlocking:    dec.Holder.IsNonBlocking(),
		Inherited:      dec.Inherited,
		InheritedFrom:  dec.Holder.InheritedFrom,
		Renewed:        dec.Renewed,
		Forced:         dec.Forced,
		ExpiresAt:      expPtr,
	}
	// Send asynchronously so a slow client cannot stall the scheduler lock.
	go func(cw *connWriter, m ServerMsg) {
		_ = cw.Send(m)
	}(w.writer, msg)
	return true, savedLeases
}

func (s *Server) evaluateQueueLocked(now time.Time) []gate.Decision {
	granted := s.scheduler.EvaluateQueue(s.cachedMetrics, now)
	if len(granted) == 0 {
		return nil
	}
	var committed []gate.Decision
	savedLeases := false
	for _, dec := range granted {
		ok, isLease := s.commitGrantLocked(dec, now)
		if ok {
			committed = append(committed, dec)
		}
		if isLease {
			savedLeases = true
		}
	}
	if savedLeases {
		_ = s.store.SaveLeases(s.scheduler.ExportLeases(now))
	}
	return committed
}

func (s *Server) notifyWaitersLocked(now time.Time) {
	for token, w := range s.waiters {
		pos, reason, retry := s.scheduler.WaiterStatus(token, s.cachedMetrics, now)
		if pos == 0 {
			continue
		}
		if pos == w.lastPos && reason == w.lastReason {
			continue
		}
		w.lastPos = pos
		w.lastReason = reason
		msg := ServerMsg{
			Type:           "wait",
			Version:        s.version,
			Position:       pos,
			Reason:         reason,
			RetryAfterSec:  int(retry.Seconds()),
			EstimateMB:     w.est.EstimateMB,
			EstimateSource: w.est.Source,
		}
		go func(cw *connWriter, m ServerMsg) {
			_ = cw.Send(m)
		}(w.writer, msg)
	}
}

func (s *Server) checkCriticalStopLocked(now time.Time) {
	if !s.cfg.CriticalStopEnabled {
		s.criticalSince = time.Time{}
		return
	}
	if s.cachedMetrics.Pressure == platform.PressureCritical && s.cachedMetrics.FreePct < 10 {
		if s.criticalSince.IsZero() {
			s.criticalSince = now
			return
		}
		if now.Sub(s.criticalSince) < 5*time.Second {
			return
		}
		victim, ok := s.scheduler.LargestBackgroundExecHolder()
		if !ok {
			return
		}
		meta := s.holdersMeta[victim.ID]
		if meta == nil || meta.stopSent {
			return
		}
		meta.stopSent = true
		s.criticalSince = time.Time{}
		go func(cw *connWriter) {
			_ = cw.Send(ServerMsg{
				Type:    "stop",
				Version: s.version,
				Reason:  "machine-critical-pressure",
			})
		}(meta.writer)
	} else {
		s.criticalSince = time.Time{}
	}
}

func (s *Server) cleanupOrphanedMetaLocked(now time.Time) {
	live := make(map[uint64]bool)
	for _, h := range s.scheduler.Holders() {
		live[h.ID] = true
	}
	for id, meta := range s.holdersMeta {
		if !live[id] {
			if meta != nil && meta.token > 0 {
				s.recordTerminalLocked(terminalJobRecord{
					token:      meta.token,
					holderID:   id,
					label:      meta.label,
					state:      "completed",
					outcome:    "exited",
					finishedAt: now,
				})
			}
			delete(s.holdersMeta, id)
		}
	}
}

func (s *Server) recordTerminalLocked(rec terminalJobRecord) {
	if rec.token == 0 {
		return
	}
	if len(s.terminalHistory) >= maxTerminalHistory {
		copy(s.terminalHistory, s.terminalHistory[1:])
		s.terminalHistory[len(s.terminalHistory)-1] = rec
		return
	}
	s.terminalHistory = append(s.terminalHistory, rec)
}

func (s *Server) handleMissingWaiterLocked(msg ClientMsg, resolveErr error, now time.Time) ServerMsg {
	if !errors.Is(resolveErr, gate.ErrWaiterNotFound) {
		return ServerMsg{Type: "error", Version: s.version, Message: resolveErr.Error()}
	}

	if h, ok, herr := s.scheduler.ResolveActiveHolder(msg.ID, msg.Label, msg.Target); herr != nil {
		return ServerMsg{Type: "error", Version: s.version, Message: herr.Error()}
	} else if ok {
		respID := h.Token
		if respID == 0 {
			respID = h.ID
		}
		age := gate.FormatDurationShort(now.Sub(h.Since))
		var msgText string
		if h.Token > 0 {
			msgText = fmt.Sprintf("job %q [id:%d] is already running (started %s ago)", h.Label, h.Token, age)
		} else {
			msgText = fmt.Sprintf("job %q is already running (started %s ago)", h.Label, age)
		}
		return ServerMsg{
			Type:           "queue_resp",
			Version:        s.version,
			ID:             respID,
			Label:          h.Label,
			Granted:        true,
			Forced:         h.Forced,
			AlreadyRunning: true,
			Message:        msgText,
		}
	}

	if rec, ok := s.findTerminalJobLocked(msg.ID, msg.Label, msg.Target); ok {
		return ServerMsg{
			Type:            "error",
			Version:         s.version,
			ID:              rec.token,
			Label:           rec.label,
			AlreadyFinished: true,
			TerminalState:   rec.state,
			Outcome:         rec.outcome,
			Message:         formatTerminalJobError(rec, now),
		}
	}

	return ServerMsg{Type: "error", Version: s.version, Message: resolveErr.Error()}
}

func (s *Server) findTerminalJobLocked(id uint64, label, target string) (terminalJobRecord, bool) {
	if id > 0 {
		for i := len(s.terminalHistory) - 1; i >= 0; i-- {
			if s.terminalHistory[i].token == id {
				return s.terminalHistory[i], true
			}
		}
		return terminalJobRecord{}, false
	}

	if label != "" {
		return s.findTerminalJobByLabelLocked(label)
	}

	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return terminalJobRecord{}, false
	}

	if parsed, err := strconv.ParseUint(trimmed, 10, 64); err == nil && parsed > 0 {
		for i := len(s.terminalHistory) - 1; i >= 0; i-- {
			if s.terminalHistory[i].token == parsed {
				return s.terminalHistory[i], true
			}
		}
		return s.findTerminalJobByLabelLocked(trimmed)
	}

	return s.findTerminalJobByLabelLocked(trimmed)
}

func (s *Server) findTerminalJobByLabelLocked(query string) (terminalJobRecord, bool) {
	// 1. Exact label match (most recent).
	for i := len(s.terminalHistory) - 1; i >= 0; i-- {
		if s.terminalHistory[i].label == query {
			return s.terminalHistory[i], true
		}
	}

	matchUniqueLabel := func(pred func(string) bool) (terminalJobRecord, bool) {
		var newest terminalJobRecord
		found := false
		for i := len(s.terminalHistory) - 1; i >= 0; i-- {
			rec := s.terminalHistory[i]
			if !pred(rec.label) {
				continue
			}
			if !found {
				newest = rec
				found = true
			} else if rec.label != newest.label {
				return terminalJobRecord{}, false
			}
		}
		return newest, found
	}

	// 2. Case-sensitive prefix match (unambiguous label).
	if rec, ok := matchUniqueLabel(func(lbl string) bool { return strings.HasPrefix(lbl, query) }); ok {
		return rec, true
	}

	// 3. Case-insensitive prefix match (unambiguous label).
	lowerQuery := strings.ToLower(query)
	return matchUniqueLabel(func(lbl string) bool { return strings.HasPrefix(strings.ToLower(lbl), lowerQuery) })
}

func formatTerminalJobError(rec terminalJobRecord, now time.Time) string {
	age := gate.FormatDurationShort(now.Sub(rec.finishedAt))
	if rec.state == "canceled" {
		return fmt.Sprintf("job %q [id:%d] was canceled before starting (%s ago)", rec.label, rec.token, age)
	}
	outcome := strings.TrimSpace(rec.outcome)
	if outcome == "" {
		outcome = "done"
	}
	return fmt.Sprintf("job %q [id:%d] already finished (%s, %s ago)", rec.label, rec.token, outcome, age)
}
