package clientruntime

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Done is read in the waiter's select after the probe lock has been released.
// Synchronize at that point instead of relying on a slow machine's timing.
type probeWaitContext struct {
	context.Context
	joined chan<- struct{}
	once   sync.Once
}

func (c *probeWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { c.joined <- struct{}{} })
	return c.Context.Done()
}

func simultaneousChecks(t *testing.T, started, release chan struct{}, run func(context.Context)) {
	t.Helper()
	const count = 100
	joined := make(chan struct{}, count-1)
	var callers sync.WaitGroup
	callers.Go(func() { run(t.Context()) })
	defer callers.Wait()
	defer close(release)
	deadline := time.After(10 * time.Second)
	select {
	case <-started:
	case <-deadline:
		t.Fatal("no probe started")
	}
	for range count - 1 {
		callers.Go(func() { run(&probeWaitContext{Context: t.Context(), joined: joined}) })
	}
	for range count - 1 {
		select {
		case <-joined:
		case <-deadline:
			t.Fatal("callers did not join the same probe")
		}
	}
}

func TestFailedDesktopProbeSharedButManualRecheckIsFresh(t *testing.T) {
	m := isolatedWindowsTools(t)
	m.recordGUI("codex", installedCodex(oldCodex))
	m.forgetGUIProbe("codex")
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	m.probeGUI = func(context.Context, string) (guiInfo, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return guiInfo{}, errors.New("temporary lookup failure")
	}
	simultaneousChecks(t, started, release, func(ctx context.Context) { m.refreshGUI(ctx, "codex") })
	if n := calls.Load(); n != 1 {
		t.Errorf("100 concurrent callers started %d desktop lookups, want 1", n)
	}
	if s := m.state("codex"); !s.GUIProbeFailed || !s.GUIInstalled || s.GUIVersion != oldCodex {
		t.Fatalf("last confirmed installation lost during lookup failure: %+v", s)
	}
	m.probeGUI = func(context.Context, string) (guiInfo, error) { return installedCodex(newCodex), nil }
	m.refreshGUI(t.Context(), "codex")
	if s := m.state("codex"); s.GUIProbeFailed || s.GUIVersion != newCodex {
		t.Fatal("explicit recheck blocked", s)
	}
}

func TestForcedCLIProbesShareOneVerification(t *testing.T) {
	m := isolatedWindowsTools(t)
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	m.probeCLI = func(string) (toolEntry, cliProbe) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return toolEntry{Program: "claude", Version: "2.1.347"}, cliFound
	}
	simultaneousChecks(t, started, release, func(ctx context.Context) {
		if !m.inspectCLI(ctx, "claude", true) {
			t.Error("forced CLI lookup did not get installed result")
		}
	})
	if n := calls.Load(); n != 1 {
		t.Fatalf("100 concurrent callers started %d forced --version checks, want 1", n)
	}
	m.inspectCLI(t.Context(), "claude", true)
	if calls.Load() != 2 {
		t.Fatal("later forced verification incorrectly served from cache")
	}
}

func TestWaitingProbeCanTakeOver(t *testing.T) {
	for _, kind := range []string{"cancel-gui", "invalidate-gui", "cancel-cli", "invalidate-cli", "force-after-receipt"} {
		t.Run(kind, func(t *testing.T) {
			m := isolatedWindowsTools(t)
			owner, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls atomic.Int32
			started, release := make(chan struct{}), make(chan struct{})
			joined := make(chan struct{}, 1)
			wait := &probeWaitContext{Context: t.Context(), joined: joined}
			first := func() bool {
				if calls.Add(1) != 1 {
					return false
				}
				close(started)
				<-release
				return true
			}
			m.probeGUI = func(context.Context, string) (guiInfo, error) {
				if first() {
					return installedCodex(oldCodex), nil
				}
				return installedCodex(newCodex), nil
			}
			m.probeCLI = func(string) (toolEntry, cliProbe) {
				if first() {
					return toolEntry{}, cliMissing
				}
				return toolEntry{Program: "codex", Version: "0.179.0"}, cliFound
			}
			gui := kind == "cancel-gui" || kind == "invalidate-gui"
			run := func(ctx context.Context, force bool) {
				if gui {
					m.refreshGUI(ctx, "codex")
				} else {
					m.inspectCLI(ctx, "codex", force)
				}
			}
			var wg sync.WaitGroup
			wg.Go(func() { run(owner, kind != "force-after-receipt") })
			<-started
			wg.Go(func() { run(wait, true) })
			select {
			case <-joined:
			case <-time.After(5 * time.Second):
				close(release)
				wg.Wait()
				t.Fatal("waiter not attached")
			}
			switch kind {
			case "cancel-gui", "cancel-cli":
				cancel()
			case "invalidate-gui", "invalidate-cli":
				m.invalidateProbes("codex")
			}
			close(release)
			wg.Wait()
			s := m.state("codex")
			if calls.Load() != 2 || (gui && s.GUIVersion != newCodex) || (!gui && s.CLIVersion != "0.179.0") {
				t.Fatalf("waiter did not take over: %d calls, %+v", calls.Load(), s)
			}
		})
	}
}
