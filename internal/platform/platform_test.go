package platform

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultHomeDirForOS(t *testing.T) {
	if got := defaultHomeDirForOS("darwin", "/Users/dev", ""); got != "/Users/dev/Library/Application Support/berth" {
		t.Fatalf("darwin path = %q", got)
	}
	if got := defaultHomeDirForOS("linux", "/home/dev", ""); got != "/home/dev/.local/share/berth" {
		t.Fatalf("linux default path = %q", got)
	}
	if got := defaultHomeDirForOS("linux", "/home/dev", "/data/xdg"); got != "/data/xdg/berth" {
		t.Fatalf("linux xdg path = %q", got)
	}
}

func TestParsePressureLevel(t *testing.T) {
	cases := []struct {
		in   string
		want PressureLevel
		ok   bool
	}{
		{"1", PressureNormal, true},
		{"normal", PressureNormal, true},
		{"2", PressureWarn, true},
		{"warn", PressureWarn, true},
		{"4", PressureCritical, true},
		{"critical", PressureCritical, true},
		{"bogus", "", false},
	}
	for _, tc := range cases {
		got, ok := ParsePressureLevel(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("ParsePressureLevel(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestFindAgentSessionMatchesNearestKnownAgent(t *testing.T) {
	tree := map[int]struct {
		ppid  int
		comm  string
		start string
	}{
		500: {ppid: 400, comm: "bash", start: "Mon Dec 16 10:00:00 2026"},
		400: {ppid: 300, comm: "/usr/local/bin/codex", start: "Mon Dec 16 09:50:00 2026"},
		300: {ppid: 1, comm: "claude", start: "Mon Dec 16 09:00:00 2026"},
	}
	lookup := func(pid int) (int, string, string, bool) {
		n, ok := tree[pid]
		return n.ppid, n.comm, n.start, ok
	}

	got := FindAgentSession(500, lookup)
	want := "codex:400|Mon Dec 16 09:50:00 2026"
	if got != want {
		t.Fatalf("FindAgentSession() = %q, want %q", got, want)
	}

	for _, name := range []string{"claude", "codex", "agy", "antigravity"} {
		t.Run("matches "+name, func(t *testing.T) {
			got := FindAgentSession(20, func(pid int) (int, string, string, bool) {
				if pid == 20 {
					return 10, "zsh", "t1", true
				}
				if pid == 10 {
					return 1, "/opt/bin/" + name, "t0", true
				}
				return 0, "", "", false
			})
			want := name + ":10|t0"
			if got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}

	if got := FindAgentSession(20, func(pid int) (int, string, string, bool) {
		if pid == 20 {
			return 1, "zsh", "t1", true
		}
		return 0, "", "", false
	}); got != "" {
		t.Fatalf("expected empty session when no agent ancestor exists, got %q", got)
	}
}

func TestDetectSessionPrefersBerthSessionEnv(t *testing.T) {
	t.Setenv("BERTH_SESSION", "claude:9001|test-session")
	if got := DetectSession(); got != "claude:9001|test-session" {
		t.Fatalf("DetectSession() = %q, want claude:9001|test-session", got)
	}
}

func TestReadLinuxMemoryMetricsFromProcAndCgroupFixtures(t *testing.T) {
	root := t.TempDir()
	procRoot := filepath.Join(root, "proc")
	cgRoot := filepath.Join(root, "cgroup")

	if err := os.MkdirAll(filepath.Join(procRoot, "pressure"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cgRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	meminfo := `MemTotal:       16777216 kB
MemFree:         2097152 kB
MemAvailable:    8388608 kB
SwapTotal:       2097152 kB
SwapFree:        1048576 kB
`
	if err := os.WriteFile(filepath.Join(procRoot, "meminfo"), []byte(meminfo), 0o600); err != nil {
		t.Fatal(err)
	}
	psi := "some avg10=12.50 avg60=5.00 avg300=1.00 total=12345\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"
	if err := os.WriteFile(filepath.Join(procRoot, "pressure", "memory"), []byte(psi), 0o600); err != nil {
		t.Fatal(err)
	}

	// Host metrics without cgroup cap: 50% available, PSI 12.50 -> warn.
	m, err := readLinuxMemoryMetrics(procRoot, filepath.Join(root, "missing-cgroup"))
	if err != nil {
		t.Fatalf("readLinuxMemoryMetrics() error: %v", err)
	}
	if m.FreePct != 50 {
		t.Fatalf("FreePct = %d, want 50", m.FreePct)
	}
	if m.Pressure != PressureWarn {
		t.Fatalf("Pressure = %q, want %q", m.Pressure, PressureWarn)
	}
	if m.TotalBytes != 16777216*1024 {
		t.Fatalf("TotalBytes = %d, want %d", m.TotalBytes, 16777216*1024)
	}

	// Cgroup v2 cap of 4 GiB with 3 GiB used -> 25% free, total capped to 4 GiB.
	if err := os.WriteFile(filepath.Join(cgRoot, "memory.max"), []byte("4294967296\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cgRoot, "memory.current"), []byte("3221225472\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m2, err := readLinuxMemoryMetrics(procRoot, cgRoot)
	if err != nil {
		t.Fatalf("readLinuxMemoryMetrics(cgroup) error: %v", err)
	}
	if m2.FreePct != 25 {
		t.Fatalf("cgroup FreePct = %d, want 25", m2.FreePct)
	}
	if m2.TotalBytes != 4294967296 {
		t.Fatalf("cgroup TotalBytes = %d, want 4294967296", m2.TotalBytes)
	}
}

func TestReadLinuxProcessTreeFootprintUsesSmapsRollupAndFallsBackToStatRSS(t *testing.T) {
	procRoot := t.TempDir()

	// Process 100 (root) -> child 101 -> grandchild 102; unrelated 200.
	writeProc := func(pid, ppid int, rssPages int, smaps string) {
		dir := filepath.Join(procRoot, itoa(pid))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		// /proc/<pid>/stat: pid (comm) state ppid ... field 24 is rss
		// Fields after (comm): 3:state 4:ppid 5..23 (19 zeros) 24:rss
		stat := itoa(pid) + " (node) S " + itoa(ppid) + " 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 " + itoa(rssPages) + "\n"
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o600); err != nil {
			t.Fatal(err)
		}
		if smaps != "" {
			if err := os.WriteFile(filepath.Join(dir, "smaps_rollup"), []byte(smaps), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	writeProc(100, 1, 1000, "Pss:               10240 kB\nSwapPss:            2048 kB\n")
	writeProc(101, 100, 500, "Pss:               20480 kB\nSwapPss:               0 kB\n")
	writeProc(102, 101, 250, "") // no smaps_rollup -> RSS fallback (250 * 4096 = 1024000 bytes)
	writeProc(200, 1, 99999, "Pss:              500000 kB\nSwapPss:               0 kB\n")

	sample, err := readLinuxProcessTreeFootprint(procRoot, 100, 4096)
	if err != nil {
		t.Fatalf("readLinuxProcessTreeFootprint() error: %v", err)
	}
	wantBytes := uint64((10240+2048+20480)*1024 + 250*4096)
	if sample.CurrentBytes != wantBytes {
		t.Fatalf("CurrentBytes = %d, want %d", sample.CurrentBytes, wantBytes)
	}
	if sample.ProcessCount != 3 {
		t.Fatalf("ProcessCount = %d, want 3", sample.ProcessCount)
	}
	if sample.Method != "smaps_rollup" {
		t.Fatalf("Method = %q, want smaps_rollup", sample.Method)
	}
}

func TestParseRunningTestProcessesDetectsPolyglotRunnersAndSkipsNoise(t *testing.T) {
	psOut := `
  101 00:12 /usr/local/bin/node /repo/node_modules/.bin/jest --maxWorkers=2
  102 00:05 /opt/homebrew/bin/bun run vitest
  103 00:08 /usr/local/go/bin/go test -race ./...
  104 00:04 /var/folders/xx/go-build123/b001/gate.test -test.paniconexit0
  105 00:09 /Users/dev/.cargo/bin/cargo test --workspace
  106 00:03 /Users/dev/.rustup/toolchains/stable/bin/rustc --crate-name app
  107 00:06 /repo/target/debug/deps/app-9a8f12c3 --nocapture
  108 00:02 /usr/bin/python3 -m pytest tests/
  109 00:15 /Applications/Xcode.app/Contents/Developer/usr/bin/xcodebuild -scheme App test
  110 00:07 /usr/bin/swift-test --parallel
  111 00:20 /Library/Java/Home/bin/java -Xmx2g org.gradle.launcher.daemon.bootstrap.GradleDaemon
  112 00:04 /Users/dev/.rbenv/shims/ruby /Users/dev/.rbenv/versions/3.3/bin/rspec
  113 00:01 /usr/local/bin/node server.js
  114 00:01 /bin/zsh -c grep pytest file.txt
  115 00:01 /usr/local/bin/berth status
  999 00:01 /usr/bin/pytest tests/
`
	procs := parseRunningTestProcesses(psOut, 999)
	gotPIDs := make(map[int]bool)
	for _, p := range procs {
		gotPIDs[p.PID] = true
	}

	for _, want := range []int{101, 102, 103, 104, 105, 106, 107, 108, 109, 110, 111, 112} {
		if !gotPIDs[want] {
			t.Errorf("expected PID %d to be detected, got %+v", want, procs)
		}
	}
	for _, skip := range []int{113, 114, 115, 999} {
		if gotPIDs[skip] {
			t.Errorf("expected PID %d to be ignored, got %+v", skip, procs)
		}
	}
}

func TestListDockerComposeProjectsReturnsNotInstalledWhenNoRuntimeOnPath(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	projects, err := ListDockerComposeProjects()
	if !errors.Is(err, ErrContainerRuntimeNotInstalled) {
		t.Fatalf("ListDockerComposeProjects() = (%v, %v), want ErrContainerRuntimeNotInstalled", projects, err)
	}
}
