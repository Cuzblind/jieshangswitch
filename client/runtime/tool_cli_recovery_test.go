package clientruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCLIRecheckDoesNotForgetWorkingExecutable(t *testing.T) {
	// Use an isolated command stub. Windows launcher coverage lives in
	// TestWindowsVersionProbeWithBatchLauncher.
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	t.Setenv("RELAY_HOME", t.TempDir())
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	f := filepath.Join(dir, "codex")
	stub := func(body string) {
		t.Helper()
		if err := os.WriteFile(f, []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	m := newToolManager()
	stub("echo 'codex-cli 0.178.0'")
	if !m.cliReady("codex") {
		t.Fatal("fixture not detected")
	}
	for _, bad := range []string{"exit 1", "echo 'temporarily unavailable'"} {
		m.forgetCLIProbe("codex")
		stub(bad)
		if !m.cliReady("codex") || m.state("codex").CLIVersion != "0.178.0" {
			t.Errorf("transient version error reported an uninstall: %+v", m.state("codex"))
		}
		if e, ok := m.cliLaunchEntry("codex"); !ok || e.Program != f {
			t.Errorf("lost launch entry: %v", e)
		}
	}
	stub("echo 'codex-cli 0.179.0'")
	if !m.inspectCLI(t.Context(), "codex", true) || m.state("codex").CLIVersion != "0.179.0" {
		t.Fatal("manual recheck did not recover")
	}
}

func TestCLIUnknownDoesNotTriggerDownloads(t *testing.T) {
	m := isolatedWindowsTools(t)
	m.probeCLI = func(string) (toolEntry, cliProbe) { return toolEntry{}, cliUnknown }
	m.isolate = true
	m.npmRegistries = []string{"https://fixture.invalid"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// A local failure must never fall back to a registry request.
	m.download = &toolDownloader{allow: func(string) bool { t.Error("download attempted"); return false }}
	err := m.installCLI(ctx, "codex", false, func(string) {})
	var f *InstallFailure
	if !errors.As(err, &f) || f.Code != "probe" {
		t.Errorf("expected a local probe error, got %v", err)
	}
}

func TestCLIProbeUnknownBlocksOnlyUnconfirmedComponents(t *testing.T) {
	m := isolatedWindowsTools(t)
	known := ToolStatus{Agent: "codex", Inspected: true, CLIInstalled: true, CLIVersion: "0.178.0", LatestCLI: "0.179.0", GUIInstalled: true, GUIVersion: oldCodex, LatestGUI: newCodex}
	m.put(known)
	entry := toolEntry{Program: "codex", Version: known.CLIVersion}
	m.entries["codex"] = entry
	m.probeCLI = func(string) (toolEntry, cliProbe) { return entry, cliUnknown }
	if !m.inspectCLI(t.Context(), "codex", true) {
		t.Fatal("last confirmed CLI was hidden")
	}
	s := m.state("codex")
	if !s.CLIProbeFailed || s.updatable("cli") || !s.updatable("gui") || !s.CLIInstalled {
		t.Fatal("wrong update scope", s)
	}
	// A successful GUI probe must not save a transient CLI failure to disk.
	m.recordGUI("codex", installedCodex(oldCodex))
	if newToolManager().state("codex").CLIProbeFailed {
		t.Fatal("transient CLI failure persisted")
	}
	m.probeCLI = func(string) (toolEntry, cliProbe) { return entry, cliFound }
	if !m.inspectCLI(t.Context(), "codex", true) || m.state("codex").CLIProbeFailed || !m.state("codex").updatable("cli") {
		t.Fatal("explicit verification did not recover")
	}
	m.probeCLI = func(string) (toolEntry, cliProbe) { return toolEntry{}, cliMissing }
	if m.inspectCLI(t.Context(), "codex", true) || m.state("codex").CLIProbeFailed {
		t.Fatal("confirmed uninstall ignored")
	}
	if _, ok := m.cliLaunchEntry("codex"); ok {
		t.Fatal("using a confirmed missing executable")
	}
}

func TestCLIReceiptCannotClearFailedLiveCheck(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	m := newToolManager()
	dir := filepath.Dir(m.receipt("codex"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "codex.exe")
	if err := os.WriteFile(program, []byte("not runnable"), 0600); err != nil {
		t.Fatal(err)
	}
	entry := toolEntry{Program: program, Version: "0.178.0"}
	raw, _ := json.Marshal(entry)
	if err := os.WriteFile(m.receipt("codex"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	m.recordLatest("codex", "0.179.0", "")
	if !m.cliReady("codex") || !m.state("codex").updatable("cli") {
		t.Fatal("receipt not used on first inspection")
	}
	if !m.inspectCLI(t.Context(), "codex", true) || !m.state("codex").CLIProbeFailed {
		t.Fatal("live failure not recorded")
	}
	m.forgetCLIProbe("codex")
	if !m.cliReady("codex") || !m.state("codex").CLIProbeFailed || m.state("codex").updatable("cli") {
		t.Fatal("cached receipt wrongly cleared failed live query", m.state("codex"))
	}
	if got, ok := m.cliLaunchEntry("codex"); !ok || got.Program != program {
		t.Fatal("lost previous launch target")
	}
	if err := os.Remove(program); err != nil {
		t.Fatal(err)
	}
	m.forgetCLIProbe("codex")
	if m.cliReady("codex") || m.state("codex").CLIProbeFailed {
		t.Fatal("confirmed removal was ignored")
	}
}

func TestCLIUnreadableReceiptIsNotAnUninstall(t *testing.T) {
	m := isolatedWindowsTools(t)
	m.isolate = true
	// A directory instead of an active.json simulates a read failure even
	// under privileged test accounts. Missing files use the normal fallback.
	if err := os.MkdirAll(m.receipt("codex"), 0700); err != nil {
		t.Fatal(err)
	}
	if m.cliReady("codex") || !m.state("codex").CLIProbeFailed {
		t.Fatal("unreadable receipt treated as no installation")
	}
	if err := os.Remove(m.receipt("codex")); err != nil {
		t.Fatal(err)
	}
	if m.inspectCLI(t.Context(), "codex", true) || m.state("codex").CLIProbeFailed {
		t.Fatal("confirmed absence was ignored")
	}
}

func TestCLICheckErrorStopsStaleCommandsAndRemoteLookup(t *testing.T) {
	m := isolatedWindowsTools(t)
	m.probeCLI = func(string) (toolEntry, cliProbe) { return toolEntry{}, cliUnknown }
	m.probeGUI = func(context.Context, string) (guiInfo, error) { return guiInfo{}, nil }
	m.download = &toolDownloader{allow: func(string) bool { t.Error("inconclusive CLI sent to registry"); return false }}
	if err := m.checkUpdates(t.Context()); !errors.Is(err, errCLIProbe) {
		t.Fatal("check hid CLI problem", err)
	}
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	a.env.ToolSnapshot = m.snapshot
	a.env.InstallDesktop = func(context.Context, string, string, func(string)) error {
		t.Error("unexpected installation")
		return nil
	}
	for _, r := range []DesktopRequest{{Action: "install-suite", Agent: "codex"}, {Action: "update-tool", Mode: "cli", Agent: "codex"}} {
		if err := a.DesktopAction(r); !errors.Is(err, errCLIProbe) || len(a.installTaskSnapshot()) != 0 {
			t.Errorf("stale control did not request recheck: %+v err=%v", r, err)
		}
	}
}

func TestCLIUnconfirmedInstallKeepsPreviousPath(t *testing.T) {
	m := isolatedWindowsTools(t)
	m.isolate = true
	m.probeCLI = func(string) (toolEntry, cliProbe) { return toolEntry{Program: "codex", Version: "0.178.0"}, cliFound }
	if !m.cliReady("codex") {
		t.Fatal("missing initial verified CLI")
	}
	m.probeCLI = func(string) (toolEntry, cliProbe) { return toolEntry{}, cliUnknown }
	err := m.installCLI(t.Context(), "codex", false, func(string) {})
	var failure *InstallFailure
	if !errors.As(err, &failure) || failure.Code != "probe" {
		t.Errorf("unconfirmed installation reported as successful: %v", err)
	}
	if e, ok := m.cliLaunchEntry("codex"); !ok || e.Version != "0.178.0" {
		t.Errorf("previous entry was lost: %v", e)
	}
}
func TestCLIFirstAccessDeniedIsNotMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mode fixture")
	}
	t.Setenv("RELAY_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	bin := cliDirs()[0]
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nexit 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	m := newToolManager()
	if m.cliReady("codex") || !m.state("codex").CLIProbeFailed {
		t.Fatal("access denied permitted a reinstall")
	}
}
