package clientruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A CLI we installed carries the version verified at install time; starting a
// large Node script just to read it again took seconds on a cold VM.
func TestManagedCLIVersionComesFromItsReceipt(t *testing.T) {
	m := newToolManager()
	m.root = t.TempDir()
	program := filepath.Join(m.root, "claude", "2.1.0", "not-runnable")
	if err := os.MkdirAll(filepath.Dir(program), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, []byte("not a program"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(toolEntry{Program: program, Version: "2.1.0"})
	if err := os.WriteFile(m.receipt("claude"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if !m.cliReady("claude") || m.state("claude").CLIVersion != "2.1.0" {
		t.Fatalf("receipt not used: %+v", m.state("claude"))
	}
	// A receipt whose program is gone is not trusted.
	_ = os.Remove(program)
	m.forgetCLIProbe("claude")
	if m.cliReady("claude") {
		t.Fatal("receipt trusted after its program was removed")
	}
}

// A probe that timed out says nothing about the install; it must not turn an
// installed CLI into "待安装".
func TestCLIProbeTimeoutKeepsLastResult(t *testing.T) {
	m := newToolManager()
	m.root = t.TempDir()
	m.put(ToolStatus{Agent: "claude", CLIInstalled: true, CLIVersion: "2.1.0", Inspected: true})
	m.probeCLI = func(string) (toolEntry, cliProbe) { return toolEntry{}, cliUnknown }
	if !m.cliReady("claude") {
		t.Fatal("timeout reported the CLI as missing")
	}
	if s := m.state("claude"); !s.CLIInstalled || s.CLIVersion != "2.1.0" {
		t.Fatalf("timeout erased the last result: %+v", s)
	}
	m.put(ToolStatus{Agent: "codex"})
	m.cliReady("codex")
	if s := m.state("codex"); s.Inspected {
		t.Fatalf("a first probe that timed out must stay 'checking': %+v", s)
	}
}

// Opening the app shows the last known versions at once, then refreshes them.
func TestLastInspectionShownAtStartup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RELAY_HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	m := newToolManager()
	m.probeCLI = func(string) (toolEntry, cliProbe) { return toolEntry{Program: "claude", Version: "2.1.0"}, cliFound }
	m.cliReady("claude")
	m.recordGUI("claude", guiInfo{Path: `C:\apps\Claude.exe`, Version: "4.29.0.0"})

	next := newToolManager()
	s := next.state("claude")
	if !s.Inspected || !s.CLIInstalled || s.CLIVersion != "2.1.0" || !s.GUIInstalled || s.GUIVersion != "4.29.0.0" {
		t.Fatalf("last inspection not shown at startup: %+v", s)
	}
	if !strings.Contains(m.diagnostics("claude"), "elapsed_ms") {
		t.Fatal("probe timing missing from diagnostics")
	}
}

func TestInspectRunsAllFourLocalProbesConcurrentlyAndDeduplicates(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	m := newToolManager()
	started := make(chan string, 8)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	var cliCalls, guiCalls atomic.Int32
	m.probeCLI = func(agent string) (toolEntry, cliProbe) {
		cliCalls.Add(1)
		started <- agent + "/cli"
		<-release
		return toolEntry{}, cliMissing
	}
	m.probeGUI = func(ctx context.Context, agent string) (guiInfo, error) {
		guiCalls.Add(1)
		started <- agent + "/gui"
		<-release
		return guiInfo{}, nil
	}
	var inspectors sync.WaitGroup
	for range 4 {
		inspectors.Go(m.inspect)
	}
	wanted := map[string]bool{"claude/cli": true, "codex/cli": true, "claude/gui": true, "codex/gui": true}
	deadline := time.After(2 * time.Second)
	for len(wanted) > 0 {
		select {
		case name := <-started:
			if !wanted[name] {
				t.Fatalf("probe started twice: %s", name)
			}
			delete(wanted, name)
		case <-deadline:
			t.Fatalf("probes waited for another probe to finish: %v", wanted)
		}
	}
	unblock()
	inspectors.Wait()
	m.inspect()
	if cliCalls.Load() != 2 || guiCalls.Load() != 2 {
		t.Fatalf("in-flight dedup or TTL failed: CLI=%d GUI=%d", cliCalls.Load(), guiCalls.Load())
	}
	restarted := newToolManager()
	restarted.probeCLI = m.probeCLI
	restarted.probeGUI = m.probeGUI
	restarted.inspect()
	if cliCalls.Load() != 2 || guiCalls.Load() != 2 {
		t.Fatalf("restart lost fresh confirmed facts: CLI=%d GUI=%d", cliCalls.Load(), guiCalls.Load())
	}
	restarted.invalidateProbes("claude")
	restarted.inspect()
	if cliCalls.Load() != 3 || guiCalls.Load() != 3 {
		t.Fatalf("explicit invalidation did not recheck Claude: CLI=%d GUI=%d", cliCalls.Load(), guiCalls.Load())
	}
}

func TestToolProbeInvalidationRejectsAnOlderInFlightResult(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	m := newToolManager()
	var calls atomic.Int32
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	m.probeCLI = func(string) (toolEntry, cliProbe) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
			return toolEntry{}, cliMissing
		}
		return toolEntry{Program: "claude", Version: "2.1.0"}, cliFound
	}
	go func() { m.cliReady("claude"); close(done) }()
	waitDesktopRead(t, started)
	m.invalidateProbes("claude")
	if !m.cliReady("claude") {
		t.Fatal("new install was not discovered")
	}
	unblock()
	waitDesktopRead(t, done)
	if s := m.state("claude"); !s.CLIInstalled || s.CLIVersion != "2.1.0" {
		t.Fatalf("stale local probe replaced the confirmed install: %+v", s)
	}
}
