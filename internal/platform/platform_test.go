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
	info := DetectSessionInfo()
	if info.ID != "claude:9001|test-session" {
		t.Fatalf("DetectSessionInfo().ID = %q, want claude:9001|test-session", info.ID)
	}
}

func TestFindSessionInfoTiersAndShellFiltering(t *testing.T) {
	lookupFrom := func(tree map[int]ProcessInfo) func(int) (ProcessInfo, bool) {
		return func(pid int) (ProcessInfo, bool) {
			p, ok := tree[pid]
			return p, ok
		}
	}

	t.Run("Tier 1 agent beats outer interactive shell", func(t *testing.T) {
		tree := map[int]ProcessInfo{
			600: {PPID: 500, TTY: "ttys003", Comm: "berth", Args: "berth acquire --label dev"},
			500: {PPID: 400, TTY: "ttys003", Comm: "zsh", Args: "zsh -c berth acquire --label dev"},
			400: {PPID: 300, TTY: "ttys000", Comm: "/usr/local/bin/claude", Args: "claude", StartTime: "Fri Dec 18 10:00:00 2026"},
			300: {PPID: 200, TTY: "ttys000", Comm: "-zsh", Args: "-zsh", StartTime: "Fri Dec 18 09:00:00 2026"},
			200: {PPID: 1, TTY: "??", Comm: "/usr/bin/login", Args: "/usr/bin/login"},
		}
		got := FindSessionInfo(600, lookupFrom(tree))
		if got.ID != "claude:400|Fri Dec 18 10:00:00 2026" || got.OwnerPID != 400 || got.OwnerPIDStart != "Fri Dec 18 10:00:00 2026" {
			t.Fatalf("got %+v, want claude pid 400", got)
		}
	})

	t.Run("Tier 1 agy skips zsh -c even when zsh -c has a real TTY", func(t *testing.T) {
		tree := map[int]ProcessInfo{
			700: {PPID: 600, TTY: "ttys003", Comm: "berth", Args: "berth acquire --label dev"},
			600: {PPID: 500, TTY: "ttys003", Comm: "zsh", Args: "zsh -c berth acquire --label dev", StartTime: "Fri Dec 18 10:02:00 2026"},
			500: {PPID: 400, TTY: "??", Comm: "/opt/bin/agy", Args: "/opt/bin/agy acp", StartTime: "Fri Dec 18 10:01:00 2026"},
			400: {PPID: 1, TTY: "??", Comm: "provider-exec", Args: "provider-exec"},
		}
		got := FindSessionInfo(700, lookupFrom(tree))
		if got.ID != "agy:500|Fri Dec 18 10:01:00 2026" || got.OwnerPID != 500 || got.OwnerPIDStart != "Fri Dec 18 10:01:00 2026" {
			t.Fatalf("got %+v, want agy pid 500", got)
		}
	})

	t.Run("Tier 2 interactive login shell and tmux pane shell", func(t *testing.T) {
		cases := []struct {
			name    string
			tree    map[int]ProcessInfo
			wantPID int
		}{
			{
				name: "terminal tab with -/bin/zsh -l",
				tree: map[int]ProcessInfo{
					500: {PPID: 400, TTY: "ttys005", Comm: "berth", Args: "berth acquire --label dev"},
					400: {PPID: 300, TTY: "ttys005", Comm: "-/bin/zsh", Args: "-/bin/zsh -l", StartTime: "t-shell"},
					300: {PPID: 200, TTY: "ttys005", Comm: "/usr/bin/login", Args: "/usr/bin/login -flpq dev"},
					200: {PPID: 1, TTY: "??", Comm: "terminal-host", Args: "terminal-host"},
				},
				wantPID: 400,
			},
			{
				name: "wrapper script walks past script subshell to parent interactive -zsh",
				tree: map[int]ProcessInfo{
					600: {PPID: 500, TTY: "ttys000", Comm: "berth", Args: "berth acquire --label dev"},
					500: {PPID: 400, TTY: "ttys000", Comm: "/bin/bash", Args: "/bin/bash ./scripts/up.sh", StartTime: "t-script"},
					400: {PPID: 300, TTY: "ttys000", Comm: "-zsh", Args: "-zsh", StartTime: "t-shell"},
					300: {PPID: 1, TTY: "??", Comm: "tmux", Args: "tmux"},
				},
				wantPID: 400,
			},
			{
				name: "bash with --rcfile and -i counts as interactive",
				tree: map[int]ProcessInfo{
					500: {PPID: 400, TTY: "pts/2", Comm: "berth", Args: "berth acquire --label dev"},
					400: {PPID: 1, TTY: "pts/2", Comm: "/bin/bash", Args: "/bin/bash --rcfile /etc/profile -i", StartTime: "t-shell"},
				},
				wantPID: 400,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := FindSessionInfo(500, lookupFrom(tc.tree))
				if tc.name == "wrapper script walks past script subshell to parent interactive -zsh" {
					got = FindSessionInfo(600, lookupFrom(tc.tree))
				}
				if got.ID != "shell:400|t-shell" || got.OwnerPID != tc.wantPID || got.OwnerPIDStart != "t-shell" {
					t.Fatalf("got %+v, want shell:%d|t-shell", got, tc.wantPID)
				}
			})
		}
	})

	t.Run("ephemeral subshells with real TTY are never misidentified as interactive", func(t *testing.T) {
		ephemeralShells := []ProcessInfo{
			{PPID: 1, TTY: "ttys003", Comm: "zsh", Args: "zsh -c berth acquire --label dev", StartTime: "t0"},
			{PPID: 1, TTY: "ttys003", Comm: "/bin/zsh", Args: "/bin/zsh -lc berth acquire --label dev", StartTime: "t0"},
			{PPID: 1, TTY: "ttys003", Comm: "/bin/bash", Args: "/bin/bash -ic berth acquire --label dev", StartTime: "t0"},
			{PPID: 1, TTY: "ttys003", Comm: "/opt/homebrew/bin/fish", Args: "/opt/homebrew/bin/fish --command berth acquire", StartTime: "t0"},
			{PPID: 1, TTY: "ttys003", Comm: "/bin/sh", Args: "/bin/sh -s", StartTime: "t0"},
			{PPID: 1, TTY: "ttys003", Comm: "/bin/bash", Args: "/bin/bash -- ./scripts/up.sh", StartTime: "t0"},
			{PPID: 1, TTY: "??", Comm: "-/bin/zsh", Args: "-/bin/zsh -l", StartTime: "t0"},
		}
		for _, sh := range ephemeralShells {
			tree := map[int]ProcessInfo{
				500: {PPID: 400, TTY: sh.TTY, Comm: "berth", Args: "berth acquire --label dev"},
				400: sh,
			}
			got := FindSessionInfo(500, lookupFrom(tree))
			if got.OwnerPID != 0 || got.ID != "" {
				t.Fatalf("ephemeral shell %+v misidentified as %+v", sh, got)
			}
		}
	})

	t.Run("launchd or headless CI yields OwnerPID 0", func(t *testing.T) {
		tree := map[int]ProcessInfo{
			500: {PPID: 400, TTY: "??", Comm: "berth", Args: "berth acquire --label bg"},
			400: {PPID: 1, TTY: "??", Comm: "/bin/sh", Args: "/bin/sh -c berth acquire --label bg", StartTime: "t0"},
		}
		got := FindSessionInfo(500, lookupFrom(tree))
		if got.OwnerPID != 0 || got.ID != "" || got.OwnerPIDStart != "" {
			t.Fatalf("expected zero SessionInfo for launchd/headless tree, got %+v", got)
		}
	})
}

func TestParsePPIDTTYCommHandlesSpacesInPath(t *testing.T) {
	ppid, tty, comm, ok := parsePPIDTTYComm("  15089 ??       /Applications/Example App.app/Contents/MacOS/Example App\n")
	if !ok || ppid != 15089 || tty != "??" || comm != "/Applications/Example App.app/Contents/MacOS/Example App" {
		t.Fatalf("parsePPIDTTYComm() = (%d, %q, %q, %v)", ppid, tty, comm, ok)
	}
}

func TestIsProcessPIDAliveAndIsProcessAlive(t *testing.T) {
	self := os.Getpid()
	if !IsProcessPIDAlive(self) {
		t.Fatalf("expected current process %d to be alive", self)
	}
	st, err := PidStartTime(self)
	if err != nil || st == "" {
		t.Fatalf("PidStartTime(%d) = (%q, %v)", self, st, err)
	}
	if !IsProcessAlive(self, st) {
		t.Fatalf("expected IsProcessAlive(%d, %q) = true", self, st)
	}
	if IsProcessAlive(self, "Mon Jan  1 00:00:00 1970") {
		t.Fatalf("expected mismatched lstart to return false")
	}
	if IsProcessPIDAlive(0) || IsProcessPIDAlive(-1) || IsProcessPIDAlive(99999999) {
		t.Fatalf("expected invalid/non-existent PIDs to return false")
	}
	if IsProcessAlive(99999999, "ignored") {
		t.Fatalf("expected dead PID to short-circuit false")
	}
}

func TestPidStartTimeConsistentAcrossTimezonesAndLocales(t *testing.T) {
	self := os.Getpid()

	t.Setenv("TZ", "UTC")
	t.Setenv("LC_ALL", "C")
	t.Setenv("LANG", "C")
	stUTC, err := PidStartTime(self)
	if err != nil || stUTC == "" {
		t.Fatalf("PidStartTime(%d) under TZ=UTC = (%q, %v)", self, stUTC, err)
	}

	t.Setenv("TZ", "Asia/Tokyo")
	t.Setenv("LC_ALL", "ja_JP.UTF-8")
	t.Setenv("LC_TIME", "ja_JP.UTF-8")
	t.Setenv("LANG", "ja_JP.UTF-8")
	stTokyo, err := PidStartTime(self)
	if err != nil || stTokyo == "" {
		t.Fatalf("PidStartTime(%d) under TZ=Asia/Tokyo = (%q, %v)", self, stTokyo, err)
	}
	if stTokyo != stUTC {
		t.Fatalf("PidStartTime mismatch across TZ: TZ=UTC %q != TZ=Asia/Tokyo %q", stUTC, stTokyo)
	}
	if !IsProcessAlive(self, stUTC) {
		t.Fatalf("expected IsProcessAlive(%d, %q) = true while caller has TZ=Asia/Tokyo", self, stUTC)
	}

	t.Setenv("TZ", "America/New_York")
	t.Setenv("LC_ALL", "fr_FR.UTF-8")
	stNY, err := PidStartTime(self)
	if err != nil || stNY != stUTC {
		t.Fatalf("PidStartTime(%d) under TZ=America/New_York = (%q, %v), want %q", self, stNY, err, stUTC)
	}
}

func TestCleanPSEnvAndParsePSStateAndLstart(t *testing.T) {
	env := cleanPSEnv([]string{
		"PATH=/usr/bin:/bin",
		"TZ=Asia/Tokyo",
		"LANG=zh_TW.UTF-8",
		"LC_ALL=ja_JP.UTF-8",
		"LC_TIME=de_DE.UTF-8",
		"BERTH_SESSION=test-1",
	})
	var tzVals, lcAllVals, langVals []string
	for _, kv := range env {
		switch {
		case len(kv) >= 3 && kv[:3] == "TZ=":
			tzVals = append(tzVals, kv)
		case len(kv) >= 7 && kv[:7] == "LC_ALL=":
			lcAllVals = append(lcAllVals, kv)
		case len(kv) >= 5 && kv[:5] == "LANG=":
			langVals = append(langVals, kv)
		case len(kv) >= 8 && kv[:8] == "LC_TIME=":
			t.Fatalf("expected LC_TIME to be stripped, got %q in %v", kv, env)
		}
	}
	if len(tzVals) != 1 || tzVals[0] != "TZ=UTC" {
		t.Fatalf("expected single TZ=UTC, got %v (full env=%v)", tzVals, env)
	}
	if len(lcAllVals) != 1 || lcAllVals[0] != "LC_ALL=C" {
		t.Fatalf("expected single LC_ALL=C, got %v (full env=%v)", lcAllVals, env)
	}
	if len(langVals) != 0 {
		t.Fatalf("expected LANG to be stripped, got %v", langVals)
	}

	if got, err := parsePSStateAndLstart("Ss+  Fri Dec 18 03:13:11 2026    \n", 42); err != nil || got != "Fri Dec 18 03:13:11 2026" {
		t.Fatalf("parsePSStateAndLstart(Ss+) = (%q, %v)", got, err)
	}
	if got, err := parsePSStateAndLstart("R    Mon Jan  5 00:04:09 2026\n", 42); err != nil || got != "Mon Jan  5 00:04:09 2026" {
		t.Fatalf("parsePSStateAndLstart(single-digit day) = (%q, %v)", got, err)
	}
	for _, zombieOut := range []string{
		"Z    Fri Dec 18 03:13:11 2026\n",
		"Z+   Fri Dec 18 03:13:11 2026\n",
	} {
		if got, err := parsePSStateAndLstart(zombieOut, 42); err == nil {
			t.Fatalf("expected zombie ps output %q to fail, got %q", zombieOut, got)
		}
	}
	for _, badOut := range []string{"", "   \n", "Ss+\n"} {
		if got, err := parsePSStateAndLstart(badOut, 42); err == nil {
			t.Fatalf("expected malformed ps output %q to fail, got %q", badOut, got)
		}
	}
}

func TestParseLinuxProcStatStartTimeAndReadLinuxPidStartTime(t *testing.T) {
	// /proc/<pid>/stat fields after ')':
	// 0:state(3) 1:ppid(4) ... 18:itrealvalue(21) 19:starttime(22) 20:vsize(23) 21:rss(24)
	buildStat := func(pid int, comm, state, startTicks string) string {
		return itoa(pid) + " (" + comm + ") " + state + " 1 100 100 0 -1 4194304 10 0 0 0 5 2 0 0 20 0 1 0 " + startTicks + " 1048576 256\n"
	}

	if ticks, ok := parseLinuxProcStatStartTime(buildStat(4242, "claude", "S", "987654321")); !ok || ticks != 987654321 {
		t.Fatalf("normal stat = (%d, %v), want (987654321, true)", ticks, ok)
	}
	if ticks, ok := parseLinuxProcStatStartTime(buildStat(4242, "Web Content (1) )\nworker", "R", "123456789")); !ok || ticks != 123456789 {
		t.Fatalf("comm with spaces/parens/newline = (%d, %v), want (123456789, true)", ticks, ok)
	}
	if ticks, ok := parseLinuxProcStatStartTime(buildStat(4242, "defunct-sh", "Z", "987654321")); ok {
		t.Fatalf("expected zombie state Z to return ok=false, got ticks=%d", ticks)
	}
	for _, malformed := range []string{
		"",
		"4242 claude S 1 2 3",
		"4242 (claude) S 1 2 3 4 5",
		buildStat(4242, "claude", "S", "not-a-uint"),
	} {
		if ticks, ok := parseLinuxProcStatStartTime(malformed); ok {
			t.Fatalf("expected malformed stat %q to fail, got ticks=%d", malformed, ticks)
		}
	}

	procRoot := t.TempDir()
	bootPath := filepath.Join(procRoot, "sys", "kernel", "random", "boot_id")
	if err := os.MkdirAll(filepath.Dir(bootPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bootPath, []byte("6f5e4d3c-2b1a-4000-8000-010203040506\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(procRoot, "501"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(procRoot, "501", "stat"), []byte(buildStat(501, "agy (main)", "S", "554433")), 0o600); err != nil {
		t.Fatal(err)
	}

	got1, err := readLinuxPidStartTime(procRoot, 501)
	if err != nil || got1 != "6f5e4d3c-2b1a-4000-8000-010203040506:554433" {
		t.Fatalf("readLinuxPidStartTime(boot 1) = (%q, %v)", got1, err)
	}

	// Simulate host reboot with identical PID and starttime ticks: boot_id prevents collision.
	if err := os.WriteFile(bootPath, []byte("aaaaaaaa-bbbb-4000-8000-cccccccccccc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got2, err := readLinuxPidStartTime(procRoot, 501)
	if err != nil || got2 == got1 {
		t.Fatalf("expected distinct identifier after reboot, got (%q, %v) vs %q", got2, err, got1)
	}

	// Fallback when boot_id is absent.
	if err := os.Remove(bootPath); err != nil {
		t.Fatal(err)
	}
	gotNoBoot, err := readLinuxPidStartTime(procRoot, 501)
	if err != nil || gotNoBoot != "554433" {
		t.Fatalf("readLinuxPidStartTime(no boot_id) = (%q, %v), want 554433", gotNoBoot, err)
	}

	// Zombie PID in /proc/<pid>/stat returns error.
	if err := os.WriteFile(filepath.Join(procRoot, "501", "stat"), []byte(buildStat(501, "agy (main)", "Z", "554433")), 0o600); err != nil {
		t.Fatal(err)
	}
	if gotZ, err := readLinuxPidStartTime(procRoot, 501); err == nil {
		t.Fatalf("expected zombie PID to return error, got %q", gotZ)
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

func TestLinuxProcStatCPUTickDeltaAndLoadAvgFallback(t *testing.T) {
	procRoot := t.TempDir()

	// Snapshot 1: user=1000 nice=100 system=400 idle=8000 iowait=200 irq=50 softirq=50 steal=200
	// busy1 = 1000+100+400+50+50+200 = 1800, idle1 = 8000+200 = 8200, total1 = 10000
	snap1 := `cpu  1000 100 400 8000 200 50 50 200 0 0
cpu0 500 50 200 4000 100 25 25 100 0 0
`
	if err := os.WriteFile(filepath.Join(procRoot, "stat"), []byte(snap1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(procRoot, "loadavg"), []byte("4.00 3.50 2.10 2/412 9876\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	sampler := &linuxCPUSampler{coldWait: 0}
	// First sample without coldWait falls back to /proc/loadavg (4.00 / 8 cores = 50%).
	pct1, src1, ok1 := sampler.read(procRoot, 8)
	if !ok1 || src1 != "proc_loadavg" || pct1 != 50 {
		t.Fatalf("first read = (%d, %q, %v), want (50, proc_loadavg, true)", pct1, src1, ok1)
	}

	// Snapshot 2: +600 user, +150 system, +200 idle, +50 iowait -> busyDelta=750, totalDelta=1000 -> 75%.
	snap2 := `cpu  1600 100 550 8200 250 50 50 200 0 0
cpu0 800 50 275 4100 125 25 25 100 0 0
`
	if err := os.WriteFile(filepath.Join(procRoot, "stat"), []byte(snap2), 0o600); err != nil {
		t.Fatal(err)
	}
	pct2, src2, ok2 := sampler.read(procRoot, 8)
	if !ok2 || src2 != "proc_stat" || pct2 != 75 {
		t.Fatalf("second read = (%d, %q, %v), want (75, proc_stat, true)", pct2, src2, ok2)
	}

	// Same snapshot again (0 elapsed ticks): preserves lastPct without returning 0%.
	pct3, src3, ok3 := sampler.read(procRoot, 8)
	if !ok3 || src3 != "proc_stat" || pct3 != 75 {
		t.Fatalf("same-tick read = (%d, %q, %v), want (75, proc_stat, true)", pct3, src3, ok3)
	}
}

func TestReadMemoryMetricsRespectsFakeCPUEnv(t *testing.T) {
	t.Setenv("BERTH_FAKE_FREE", "55")
	t.Setenv("BERTH_FAKE_PRESSURE", "normal")
	t.Setenv("BERTH_FAKE_CPU", "83")

	m, err := ReadMemoryMetrics()
	if err != nil {
		t.Fatalf("ReadMemoryMetrics() error: %v", err)
	}
	if !m.CPUSupported || m.CPUPct != 83 || m.CPUSource != "fake" || m.CPUs < 1 {
		t.Fatalf("unexpected CPU metrics: %+v", m)
	}
}

func TestReadMemoryMetricsLiveReturnsBoundedFreePctAndSource(t *testing.T) {
	t.Setenv("BERTH_FAKE_FREE", "")
	t.Setenv("BERTH_FAKE_PRESSURE", "")
	t.Setenv("BERTH_FAKE_CPU", "")

	m, err := ReadMemoryMetrics()
	if err != nil {
		t.Fatalf("ReadMemoryMetrics() error: %v", err)
	}
	if m.FreePct < 0 || m.FreePct > 100 {
		t.Fatalf("FreePct = %d, want 0..100", m.FreePct)
	}
	if m.FreeSource == "" || m.Pressure == "" {
		t.Fatalf("expected non-empty FreeSource and Pressure, got %+v", m)
	}
	if m.EffectiveTotalMB() <= 0 {
		t.Fatalf("expected positive EffectiveTotalMB(), got %d (%+v)", m.EffectiveTotalMB(), m)
	}
}

func TestDarwinMemoryStatusFreePctAllowsZeroAndRejectsOutOfRange(t *testing.T) {
	for _, valid := range []uint32{0, 1, 32, 100} {
		got, err := darwinMemoryStatusFreePct(valid, nil)
		if err != nil || got != int(valid) {
			t.Fatalf("darwinMemoryStatusFreePct(%d, nil) = (%d, %v), want (%d, nil)", valid, got, err, valid)
		}
	}
	for _, invalid := range []uint32{101, 255, ^uint32(0)} {
		if got, err := darwinMemoryStatusFreePct(invalid, nil); err == nil {
			t.Fatalf("darwinMemoryStatusFreePct(%d, nil) = (%d, nil), expected error", invalid, got)
		}
	}
	if got, err := darwinMemoryStatusFreePct(0, errors.New("sysctl unavailable")); err == nil {
		t.Fatalf("expected sysctl error to propagate, got (%d, nil)", got)
	}
}
