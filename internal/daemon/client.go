package daemon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/xrchitron/berth/internal/version"
)

// Client wraps an NDJSON Unix socket connection to the berth daemon.
type Client struct {
	conn net.Conn
	sc   *bufio.Scanner
}

// Dial connects to an already-running daemon socket under homeDir.
func Dial(homeDir string) (*Client, error) {
	return DialTimeout(homeDir, 500*time.Millisecond)
}

// DialTimeout connects to an already-running daemon socket under homeDir within timeout.
func DialTimeout(homeDir string, timeout time.Duration) (*Client, error) {
	if timeout <= 0 {
		timeout = 500 * time.Millisecond
	}
	conn, err := net.DialTimeout("unix", SocketPath(homeDir), timeout)
	if err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	return &Client{conn: conn, sc: sc}, nil
}

// DialOptions configures optional overrides for DialOrStartWithOptions.
type DialOptions struct {
	CallerVersion string
	StartDaemon   func(homeDir string) error
}

// DialOrStart connects to the daemon, auto-spawning a detached `berth daemon` if needed.
// When both this binary and the running daemon carry release semvers and this binary is
// strictly newer, it sends `retire` to hand off when idle (or keeps using the running
// daemon if it replies `busy`).
func DialOrStart(homeDir string) (*Client, error) {
	return DialOrStartWithOptions(homeDir, DialOptions{})
}

// DialOrStartWithOptions connects to or starts the daemon using optional version/spawner overrides.
func DialOrStartWithOptions(homeDir string, opts DialOptions) (*Client, error) {
	callerVer := opts.CallerVersion
	if callerVer == "" {
		callerVer = version.Current()
	}
	startFn := opts.StartDaemon
	if startFn == nil {
		startFn = spawnDetachedDaemon
	}

	c, err := Dial(homeDir)
	if err == nil {
		upgraded, upgErr, retryColdStart := maybeUpgradeDaemon(c, homeDir, callerVer, startFn)
		if !retryColdStart {
			return upgraded, upgErr
		}
	}

	return startAndDial(homeDir, startFn)
}

func maybeUpgradeDaemon(c *Client, homeDir, callerVer string, startFn func(string) error) (*Client, error, bool) {
	if _, ok := version.ParseReleaseSemver(callerVer); !ok {
		return c, nil, false
	}
	resp, err := c.Send(ClientMsg{Type: "status"})
	if err != nil {
		_ = c.Close()
		return nil, nil, true
	}
	if !version.IsNewerRelease(callerVer, resp.Version) {
		return c, nil, false
	}

	retireResp, err := c.Send(ClientMsg{Type: "retire"})
	if err == nil && retireResp.Type == "busy" {
		return c, nil, false
	}
	_ = c.Close()

	sockPath := SocketPath(homeDir)
	waitUnlink := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(waitUnlink) {
		if _, statErr := os.Stat(sockPath); os.IsNotExist(statErr) {
			break
		}
		if nc, dialErr := Dial(homeDir); dialErr == nil {
			if stResp, stErr := nc.Send(ClientMsg{Type: "status"}); stErr == nil && !version.IsNewerRelease(callerVer, stResp.Version) {
				return nc, nil, false
			}
			_ = nc.Close()
		}
		time.Sleep(20 * time.Millisecond)
	}

	nc, startErr := startAndDial(homeDir, startFn)
	return nc, startErr, false
}

func startAndDial(homeDir string, startFn func(string) error) (*Client, error) {
	sockPath := SocketPath(homeDir)
	var lastStartErr error
	var lastDialErr error
	var lastStartAt time.Time

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if lastStartAt.IsZero() || time.Since(lastStartAt) >= 150*time.Millisecond {
			lastStartErr = startFn(homeDir)
			lastStartAt = time.Now()
		}
		c, err := Dial(homeDir)
		if err == nil {
			return c, nil
		}
		lastDialErr = err
		time.Sleep(25 * time.Millisecond)
	}
	if lastStartErr != nil {
		return nil, fmt.Errorf("auto-start berth daemon: %w", lastStartErr)
	}
	return nil, fmt.Errorf("timed out connecting to %s after starting daemon: %w", sockPath, lastDialErr)
}

func spawnDetachedDaemon(homeDir string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "daemon")
	cmd.Env = append(os.Environ(), "BERTH_HOME="+homeDir)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	// Detach: do not wait for the daemon child.
	_ = cmd.Process.Release()
	return nil
}

// Write sends a single NDJSON message without waiting for a response.
func (c *Client) Write(msg ClientMsg) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = c.conn.Write(append(data, '\n'))
	return err
}

// Send writes msg and reads one ServerMsg response.
func (c *Client) Send(msg ClientMsg) (ServerMsg, error) {
	if err := c.Write(msg); err != nil {
		return ServerMsg{}, err
	}
	return c.ReadWithTimeout(10 * time.Second)
}

// ReadWithTimeout reads the next NDJSON ServerMsg before timeout expires.
func (c *Client) ReadWithTimeout(timeout time.Duration) (ServerMsg, error) {
	if timeout > 0 {
		_ = c.conn.SetReadDeadline(time.Now().Add(timeout))
	} else {
		_ = c.conn.SetReadDeadline(time.Time{})
	}
	if !c.sc.Scan() {
		if err := c.sc.Err(); err != nil {
			return ServerMsg{}, err
		}
		return ServerMsg{}, net.ErrClosed
	}
	var resp ServerMsg
	if err := json.Unmarshal(c.sc.Bytes(), &resp); err != nil {
		return ServerMsg{}, err
	}
	return resp, nil
}

// Status queries the daemon's current status snapshot.
func (c *Client) Status() (*StatusResponse, error) {
	resp, err := c.Send(ClientMsg{Type: "status"})
	if err != nil {
		return nil, err
	}
	if resp.Type == "error" {
		return nil, fmt.Errorf("%s", resp.Message)
	}
	if resp.Status == nil {
		return nil, fmt.Errorf("empty status response")
	}
	return resp.Status, nil
}

// Stats queries learned weights and telemetry summaries.
func (c *Client) Stats(reset bool, window time.Duration) (*StatsResponse, error) {
	return c.StatsWithLimit(reset, window, 0)
}

// StatsWithLimit queries learned weights (capped to limit when limit > 0) and telemetry summaries.
func (c *Client) StatsWithLimit(reset bool, window time.Duration, limit int) (*StatsResponse, error) {
	resp, err := c.Send(ClientMsg{
		Type:      "stats",
		Reset:     reset,
		WindowSec: int(window.Seconds()),
		Limit:     limit,
	})
	if err != nil {
		return nil, err
	}
	if resp.Type == "error" {
		return nil, fmt.Errorf("%s", resp.Message)
	}
	if resp.Stats == nil {
		return nil, fmt.Errorf("empty stats response")
	}
	st := resp.Stats
	if st.LearnedTotalCount == 0 && len(st.Learned) > 0 {
		st.LearnedTotalCount = len(st.Learned)
	}
	if limit > 0 && len(st.Learned) > limit {
		st.Learned = st.Learned[:limit]
	}
	return st, nil
}

// QueueOverrideError carries structured metadata returned by the daemon when a queue override fails
// (for example, when targeting a job that already finished or was canceled).
type QueueOverrideError struct {
	Message         string
	ID              uint64
	Label           string
	AlreadyFinished bool
	TerminalState   string
	Outcome         string
}

func (e *QueueOverrideError) Error() string {
	return e.Message
}

// QueueBump promotes a queued job to the front of the queue (respecting normal admission gates).
func (c *Client) QueueBump(id uint64, label, target string) (ServerMsg, error) {
	return c.sendQueueOverride("queue_bump", id, label, target)
}

// QueueForce immediately force-starts a queued job, bypassing all admission gates.
func (c *Client) QueueForce(id uint64, label, target string) (ServerMsg, error) {
	return c.sendQueueOverride("queue_force", id, label, target)
}

func (c *Client) sendQueueOverride(msgType string, id uint64, label, target string) (ServerMsg, error) {
	resp, err := c.Send(ClientMsg{
		Type:   msgType,
		ID:     id,
		Label:  label,
		Target: target,
	})
	if err != nil {
		return ServerMsg{}, err
	}
	if resp.Type == "error" {
		if strings.Contains(resp.Message, "unknown message type") {
			return ServerMsg{}, fmt.Errorf("running berth daemon (%s) does not support queue overrides yet; wait for active jobs to drain so it can restart with the newer binary", resp.Version)
		}
		return resp, &QueueOverrideError{
			Message:         resp.Message,
			ID:              resp.ID,
			Label:           resp.Label,
			AlreadyFinished: resp.AlreadyFinished,
			TerminalState:   resp.TerminalState,
			Outcome:         resp.Outcome,
		}
	}
	return resp, nil
}

// Close closes the underlying Unix socket connection.
func (c *Client) Close() error {
	if c.conn == nil {
		return nil
	}
	return c.conn.Close()
}
