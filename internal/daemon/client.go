package daemon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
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

// DialOrStart connects to the daemon, auto-spawning a detached `berth daemon` if needed.
// If the running daemon reports an older release version than this binary, it sends `retire`
// and starts the newer version.
func DialOrStart(homeDir string) (*Client, error) {
	c, err := Dial(homeDir)
	if err == nil {
		if upgraded, err2 := maybeUpgradeDaemon(c, homeDir); err2 == nil && upgraded != nil {
			return upgraded, nil
		}
		return c, nil
	}

	if err := spawnDetachedDaemon(homeDir); err != nil {
		return nil, fmt.Errorf("auto-start berth daemon: %w", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c, err = Dial(homeDir)
		if err == nil {
			return c, nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	return nil, fmt.Errorf("timed out connecting to %s after starting daemon: %w", SocketPath(homeDir), err)
}

func maybeUpgradeDaemon(c *Client, homeDir string) (*Client, error) {
	myVer := version.Current()
	if myVer == "" || myVer == "dev" {
		return nil, nil
	}
	resp, err := c.Send(ClientMsg{Type: "status"})
	if err != nil || resp.Version == "" || resp.Version == myVer || resp.Version == "dev" {
		return nil, nil
	}
	// Running daemon version differs from this release binary; request graceful retirement.
	_, _ = c.Send(ClientMsg{Type: "retire"})
	_ = c.Close()

	// Wait briefly for the retiring daemon to release berth.sock.
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(SocketPath(homeDir)); os.IsNotExist(err) {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if err := spawnDetachedDaemon(homeDir); err != nil {
		return nil, err
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		nc, err := Dial(homeDir)
		if err == nil {
			return nc, nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	return nil, fmt.Errorf("daemon did not restart after retire")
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
	resp, err := c.Send(ClientMsg{
		Type:      "stats",
		Reset:     reset,
		WindowSec: int(window.Seconds()),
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
	return resp.Stats, nil
}

// Close closes the underlying Unix socket connection.
func (c *Client) Close() error {
	if c.conn == nil {
		return nil
	}
	return c.conn.Close()
}
