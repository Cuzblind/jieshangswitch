package clientruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	oldCodex = "26.1209.5187.0"
	newCodex = "26.1215.2850.0"
)

func isolatedWindowsTools(t *testing.T) *toolManager {
	t.Helper()
	t.Setenv("RELAY_HOME", t.TempDir())
	m := newToolManager()
	m.goos = "windows"
	return m
}

func installedCodex(version string) guiInfo {
	return guiInfo{Path: `C:\Program Files\WindowsApps\OpenAI.Codex\app\ChatGPT.exe`, Version: version,
		PackageName: "OpenAI.Codex", Publisher: codexPublisher, PackageStatus: "Ok", AppID: "App"}
}

// Run the actual scripts without touching a Windows installation or
// querying a user's log. Use Windows PowerShell 5 on Windows, pwsh elsewhere.
func runAppxFixture(t *testing.T, script string, expectedExit int) string {
	t.Helper()
	shell := "pwsh"
	if runtime.GOOS == "windows" {
		shell = "powershell.exe"
	}
	path, err := exec.LookPath(shell)
	if err != nil {
		t.Skip("PowerShell is unavailable")
	}
	timeout := 20 * time.Second
	if runtime.GOOS == "windows" && runtime.GOARCH == "arm64" {
		// Windows PowerShell can take over 20 seconds to start on ARM64 CI.
		// Keep this allowance local to the isolated script fixtures.
		timeout = time.Minute
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(os.Environ(), "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off", "JIESHANGAI_MSIX=mock-only")
	out, err := cmd.CombinedOutput()
	// Killing a timed-out process can also produce the expected exit code 1.
	if ctx.Err() != nil {
		t.Fatalf("%s fixture stopped after %s: %v", shell, timeout, ctx.Err())
	}
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != expectedExit {
		t.Fatalf("unexpected script result: %v, %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestAppxPowerShellOnlyReportsScopedCodes(t *testing.T) {
	const id = "32aa1212-e2f4-4e50-ac7b-cc0c2667b980"
	out := runAppxFixture(t, `
function Add-AppxPackage { param($Path,$ErrorAction)
  throw 'Error 0x80070005 windows.appExecutionAlias at C:\Users\PRIVATE\test.msix, HRESULT 0x80073CF6 [ActivityId] `+id+`'
}
`+currentUserAppxScript, 3)
	if !strings.Contains(out, "ActivityId="+id) || strings.Contains(out, "PRIVATE") || appxNeedsElevation(out) {
		t.Fatal("unsafe or incomplete PowerShell result", out)
	}
	f := processFailure("install", "mirror", out, errors.New("exit 3"))
	if f.Code != "permission" || f.appxDiagnostic() != "0X80073CF6 0X80070005 windows.appexecutionalias" {
		t.Fatal(f.appxDiagnostic())
	}
	out = runAppxFixture(t, `
function Get-AppxLog { param($ActivityId,$ErrorAction)
  if ($ActivityId -ne '`+id+`') {throw 'wrong deployment'}
  [pscustomobject]@{Level=2;Message='windows.firewallRules 0x80070422 windows.PRIVATE'}
  [pscustomobject]@{Level=4;Message='0x80073D28 windows.service'}
}
$env:JIESHANGAI_APPX_ACTIVITY='`+id+`'
`+appxLogScript, 0)
	if strings.Join(strings.Fields(out), " ") != "windows.firewallRules 0x80070422" {
		t.Fatal("log returned irrelevant details", out)
	}
}

func TestAppxPowerShellInspectionDistinguishesErrorMissingAndInstalled(t *testing.T) {
	script := inspectGUIScript([]string{"OpenAI.Codex"})
	const mock = `function Get-AppxPackage {param($Name,$ErrorAction)
  if ($Name -ne 'OpenAI.Codex' -or $ErrorAction -ne 'Stop') {throw 'incorrect query'}
  [pscustomobject]@{Name=$Name;Version=[version]'26.1215.2850.0';Status='NeedsRemediation';Publisher='CN=example';PackageFamilyName='OpenAI.Codex_Test';InstallLocation=$HOME}
}
function Get-AppxPackageManifest {param($Package)
  [xml]'<Package><Applications><Application Id="App" Executable="app/ChatGPT.exe" /></Applications></Package>'
}
`
	var info guiInfo
	out := runAppxFixture(t, mock+script, 0)
	if json.Unmarshal([]byte(out), &info) != nil || info.AppID != "App" || info.PackageName != "OpenAI.Codex" ||
		!info.registrationIssue() || info.Publisher != "CN=example" || info.Version != newCodex {
		t.Fatal("missing package identity or health", out)
	}
	if out := runAppxFixture(t, "function Get-AppxPackage {}\n"+script, 0); out != "" {
		t.Fatal("absent package returned data", out)
	}
	runAppxFixture(t, "function Get-AppxPackage {throw 'failed'}\n"+script, 1)
}

func TestAppxPowerShellChoosesAHealthyDesktopAndItsApplication(t *testing.T) {
	// Store and direct releases can coexist, and a manifest can include a
	// helper before the main app. Version may arrive as text.
	const mock = `function Get-AppxPackage {param($Name,$ErrorAction)
  if ($Name -eq 'Claude') {
    [pscustomobject]@{Name=$Name;Version='20.0.0.0';Status='NeedsRemediation';PackageFamilyName='Claude_2';InstallLocation=$HOME}
  } else {
    foreach ($v in '9.1.0.0','10.0.0.0') {
      [pscustomobject]@{Name=$Name;Version=$v;Status='Ok';PackageFamilyName='AnthropicPBC.Claude_1';InstallLocation=$HOME}
    }
  }
}
function Get-AppxPackageManifest {param($Package)
  [xml]'<Package xmlns:uap="http://schemas.microsoft.com/appx/manifest/uap/windows10"><Applications><Application Id="ClaudeDirect" Executable="app/Claude.exe"><uap:VisualElements AppListEntry="none"/></Application><Application Id="Helper" Executable="app/helper.exe"/><Application Id="Claude" Executable="app/Claude.exe"/></Applications></Package>'
}
`
	var info guiInfo
	out := runAppxFixture(t, mock+inspectGUIScript([]string{"AnthropicPBC.Claude", "Claude"}), 0)
	if json.Unmarshal([]byte(out), &info) != nil || info.AppID != "Claude" || info.Version != "10.0.0.0" || info.registrationIssue() {
		t.Fatal("wrong launch target", out)
	}
}

func TestAppxFailureOnlyUsesTheFailedDeployment(t *testing.T) {
	const id = "32aa1212-e2f4-4e50-ac7b-cc0c2667b980"
	const original = "JIESHANGAI_APPX_USER: 0x80073CF6 ActivityId=" + id
	calls := 0
	lookup := func(ctx context.Context, got string) (string, error) {
		calls++
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 5*time.Second || got != id {
			t.Fatal("unbounded or misdirected lookup", got)
		}
		return "0x80073CF6 0x80070005 windows.appExecutionAlias 0x80070005", nil
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, input := range []string{"0x80073CF6", "0x80073CF6 ActivityId=bogus", "0x80073CF6 ActivityId=00000000-0000-0000-0000-000000000000", "0x80073D02 ActivityId=" + id} {
		if got := withAppxEvents(context.Background(), input, lookup); got != input {
			t.Fatal("unrelated Windows event used", got)
		}
	}
	if got := withAppxEvents(cancelled, original, lookup); got != original || calls != 0 {
		t.Fatal("cancelled or unscoped log lookup")
	}
	got := withAppxEvents(context.Background(), original, lookup)
	if calls != 1 || !strings.Contains(got, "0x80070005") {
		t.Fatal("missed deployment detail")
	}
	f := processFailure("install", "mirror", got, errors.New("private output"))
	if f.Code != "permission" || f.NativeCode != "0X80073CF6" || strings.Join(f.AppxCodes, ",") != "0X80070005" || f.AppxExtension != "windows.appexecutionalias" {
		t.Fatalf("lost registration cause: %+v", f)
	}
	if got := withAppxEvents(context.Background(), original, func(context.Context, string) (string, error) {
		return "0x80073D28", errors.New("unavailable")
	}); got != original {
		t.Fatal("a failed event query changed the result")
	}
}

func TestAppxRegistrationFailureIsActionableAndPrivate(t *testing.T) {
	for _, tc := range []struct{ inner, class, hint string }{
		{"", "registration", "Windows 未能注册"},
		{"0x80070422", "service", "服务已被禁用"},
		{"0x80070005", "permission", "拒绝"},
		{"0x80073D02", "busy", "保存任务"},
		{"0x80070070", "disk", "空间不足"},
		{"0x80073D01", "policy", "安装策略"},
		{"0x80073CF3", "dependency", "依赖"},
	} {
		t.Run(tc.class, func(t *testing.T) {
			m := isolatedWindowsTools(t)
			raw := "0x80073D28 windows.service\nJIESHANGAI_APPX_ERROR: 0x80073CF6 " + tc.inner +
				" windows.firewallRules token=PRIVATE C:\\Users\\secret-name\\foo\nJIESHANGAI_ELEVATION_FAILED exit=3"
			f := processFailure("install", "mirror", raw, errors.New(raw))
			if f.Code != tc.class || f.NativeCode != "0X80073CF6" || !strings.Contains(f.Message, tc.hint) || f.AppxExtension != "windows.firewallrules" {
				t.Fatalf("unexpected diagnosis: %+v", f)
			}
			m.beginComponent("codex", "gui", newCodex)
			m.componentError("codex", "gui", f)
			reloaded := newToolManager()
			report := reloaded.diagnostics("codex")
			if !strings.Contains(report, "0X80073CF6") || !strings.Contains(report, strings.ToUpper(tc.inner)) || !strings.Contains(report, "windows.firewallrules") {
				t.Fatal("support report lost the actionable codes")
			}
			for _, forbidden := range []string{"PRIVATE", "secret-name", "80073D28", "windows.service"} {
				if strings.Contains(report, forbidden) {
					t.Fatal("report includes superseded or raw details", forbidden)
				}
			}
		})
	}
}

func TestAppxDeploymentRechecksStoreRaceAndPackageFamily(t *testing.T) {
	pkg := msixIdentity{Name: "OpenAI.Codex", Publisher: codexPublisher, Version: newCodex}
	for _, tc := range []struct {
		name               string
		current            guiInfo
		update, skip, fail bool
	}{
		{"fresh", guiInfo{}, false, false, false},
		{"store completed install", installedCodex(oldCodex), false, true, false},
		{"regular update", installedCodex(oldCodex), true, false, false},
		{"store completed update", installedCodex(newCodex), true, true, false},
		{"store ahead", installedCodex("26.1222.0.0"), true, true, false},
		{"removed during download", guiInfo{}, true, false, true},
		{"source changed", guiInfo{Path: "x", PackageName: pkg.Name, Publisher: "other", Version: oldCodex}, true, false, true},
		{"unhealthy", guiInfo{Path: "x", PackageStatus: "NeedsRemediation"}, false, false, true},
		{"broken during update", guiInfo{Path: "x", PackageName: pkg.Name, Publisher: pkg.Publisher, Version: oldCodex, PackageStatus: "NeedsRemediation"}, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			done, err := checkAppxDeployment(tc.current, pkg, tc.update, newCodex)
			if done != tc.skip || (err != nil) != tc.fail {
				t.Fatal(done, err)
			}
		})
	}
	store := guiInfo{Path: "claude.exe", PackageName: "AnthropicPBC.Claude", Publisher: "CN=0ed83b57-1fa9-465c-98f8-41f190d0df7f", Version: "3.6.0.0"}
	_, err := checkAppxDeployment(store, msixIdentity{Name: "Claude", Publisher: claudePublisher}, true, "19.3.0.0")
	var f *InstallFailure
	if !errors.As(err, &f) || f.Code != "channel" || f.Source != "msstore" {
		t.Fatal("direct Claude package must not replace the Store edition")
	}
	m := isolatedWindowsTools(t)
	m.beginComponent("claude", "gui", "19.3.0.0")
	m.componentError("claude", "gui", err)
	opened := ""
	a := App{env: Env{GOOS: "windows", ToolSnapshot: m.snapshot, Open: func(target string) error { opened = target; return nil }}}
	if err := a.DesktopAction(DesktopRequest{Action: "update-tool", Agent: "claude", Mode: "guide-gui"}); err != nil ||
		opened != "https://apps.microsoft.com/detail/9p6k58ths811" {
		t.Fatal("wrong update channel", err, opened)
	}
}

func TestWindowsFailedDeploymentRechecksBeforeReporting(t *testing.T) {
	for _, tc := range []string{"old", "missing", "rollback", "target", "newer", "unhealthy", "timeout", "other-package", "cancelled", "signature"} {
		t.Run(tc, func(t *testing.T) {
			m := isolatedWindowsTools(t)
			m.recordGUI("codex", installedCodex(oldCodex))
			m.beginComponent("codex", "gui", newCodex)
			code := "0x80073CF6"
			if tc == "signature" {
				code = "0x800b0109"
			}
			f := processFailure("install", "mirror", code, errors.New("deploy failed"))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			probes := 0
			m.probeGUI = func(ctx context.Context, agent string) (guiInfo, error) {
				probes++
				if _, ok := ctx.Deadline(); !ok || agent != "codex" {
					t.Fatal("wrong probe")
				}
				info := installedCodex(newCodex)
				switch tc {
				case "target":
				case "old":
					info.Version = oldCodex
				case "newer":
					info.Version = "26.1222.0.0"
				case "unhealthy":
					info.PackageStatus = "NeedsRemediation"
				case "missing":
					return guiInfo{}, nil
				case "rollback":
					if probes == 1 {
						return guiInfo{}, nil
					}
					info.Version = oldCodex
				case "timeout":
					return guiInfo{}, context.DeadlineExceeded
				case "other-package":
					info.Publisher = "CN=wrong"
				case "cancelled":
					cancel()
				case "signature":
					t.Fatal("cannot supersede trust errors")
				}
				return info, nil
			}
			err := m.checkAppxResult(ctx, "codex", newCodex, f)
			ok := tc == "target" || tc == "newer"
			if (err == nil) != ok {
				t.Fatal("unexpected result", err)
			}
			if !ok && err != f {
				t.Fatal("lost native failure")
			}
			s := m.state("codex")
			if (tc == "old" || tc == "timeout" || tc == "cancelled" || tc == "rollback") && (!s.GUIInstalled || s.GUIVersion != oldCodex) {
				t.Fatal("lost previous installation")
			}
			if (tc == "rollback" || tc == "missing") && probes != 2 || tc == "missing" && s.GUIInstalled {
				t.Fatal("rollback status was not confirmed", probes, s.GUIInstalled)
			}
			if tc == "unhealthy" && !s.GUIRegistrationIssue {
				t.Fatal("unhealthy version marked ready")
			}
		})
	}
}

func TestUpdateOperationSurvivesRestartAndIsRetiredByActualTarget(t *testing.T) {
	m := isolatedWindowsTools(t)
	m.recordGUI("codex", installedCodex(oldCodex))
	m.recordLatest("codex", "0.179.0", newCodex)
	m.beginComponent("codex", "gui", newCodex)
	m.component("codex", "gui", "running", "正在从加速镜像获取官方桌面版……", nil)
	m.componentError("codex", "gui", processFailure("install", "mirror", "0x80073cf6", errors.New("failed")))
	m.beginComponent("codex", "cli", "0.179.0")
	m.componentError("codex", "cli", errors.New("CLI failed"))
	m = newToolManager()
	m.goos = "windows"
	m.recordLatest("codex", "", "26.1222.0.0")
	m.recordGUI("codex", installedCodex(oldCodex))
	s := m.state("codex")
	if !s.GUIInstalled || s.GUIInstall.Failure == nil || s.GUIInstall.Operation != "update" || s.GUIInstall.TargetVersion != newCodex {
		t.Fatalf("restart lost update: %+v", s.GUIInstall)
	}
	broken := installedCodex(newCodex)
	broken.PackageStatus = "NeedsRemediation"
	m.recordGUI("codex", broken)
	if m.state("codex").GUIInstall.Failure == nil {
		t.Fatal("unhealthy registration cleared error")
	}
	m.recordGUI("codex", installedCodex(newCodex))
	s = newToolManager().state("codex")
	if s.GUIInstall.Failure != nil || s.GUIInstall.Status != "ready" || s.CLIInstall.Failure == nil {
		t.Fatal("wrong failures after successful external update", s)
	}
	m.probeCLI = func(string) (toolEntry, cliProbe) { return toolEntry{Program: "codex", Version: "0.179.0"}, cliFound }
	m.inspectCLI(context.Background(), "codex", true)
	if newToolManager().state("codex").CLIInstall.Failure != nil {
		t.Fatal("CLI error not retired")
	}
}

func TestWindowsGUIProbeFailurePreservesVersionAndNeverStartsDeployment(t *testing.T) {
	m := isolatedWindowsTools(t)
	m.recordGUI("codex", installedCodex(oldCodex))
	m.recordLatest("codex", "", newCodex)
	m.probeGUI = func(ctx context.Context, agent string) (guiInfo, error) {
		if _, ok := ctx.Deadline(); !ok || agent != "codex" {
			t.Error("unbounded or misdirected query")
		}
		return guiInfo{}, errors.New("private windows error")
	}
	err := m.install(t.Context(), "codex", "update-gui", func(string) { t.Error("unexpected install") })
	if !errors.Is(err, errGUIProbe) {
		t.Fatal(err)
	}
	s := newToolManager().state("codex")
	if !s.GUIInstalled || s.GUIVersion != oldCodex || s.GUIInstall.Failure.Code != "probe" ||
		s.GUIInstall.TargetVersion != newCodex || strings.Contains(m.diagnostics("codex"), "private windows error") {
		t.Fatal("inconclusive query replaced previous state", s)
	}
	m.recordGUI("codex", installedCodex(oldCodex))
	if s = m.state("codex"); s.GUIInstall.Failure != nil || !s.updatable("gui") {
		t.Fatal("completed probe failed to restore update option", s)
	}
}

func TestWindowsRecheckAfterRestart(t *testing.T) {
	for _, tc := range []struct {
		name        string
		second      guiInfo
		err         error
		wantVersion string
	}{
		{"rolled back", installedCodex(oldCodex), nil, oldCodex},
		{"repaired", installedCodex(newCodex), nil, newCodex},
		{"confirmed missing", guiInfo{}, nil, ""},
		{"query failed", guiInfo{}, errors.New("private error"), oldCodex},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := isolatedWindowsTools(t)
			m.recordGUI("codex", installedCodex(oldCodex))
			m.recordLatest("codex", "", newCodex)
			m.beginComponent("codex", "gui", newCodex)
			m.componentError("codex", "gui", processFailure("install", "mirror", "0x80073CF6", errors.New("failed")))
			m = newToolManager()
			m.goos = "windows"
			calls := 0
			m.probeGUI = func(context.Context, string) (guiInfo, error) {
				calls++
				if calls == 1 {
					return guiInfo{}, nil
				}
				return tc.second, tc.err
			}
			m.refreshGUI(t.Context(), "codex")
			for _, s := range []ToolStatus{m.state("codex"), newToolManager().state("codex")} {
				if calls != 2 || s.GUIVersion != tc.wantVersion || s.GUIInstalled != (tc.wantVersion != "") ||
					s.GUIInstall == nil || (s.GUIInstall.Failure == nil) != (tc.wantVersion == newCodex) {
					t.Fatalf("calls=%d installed=%t version=%q status=%+v", calls, s.GUIInstalled, s.GUIVersion, s.GUIInstall)
				}
			}
		})
	}
}

func TestWindowsRecheckBeforeUpdateAndLaunch(t *testing.T) {
	for _, action := range []string{"launch", "update"} {
		t.Run(action, func(t *testing.T) {
			m := isolatedWindowsTools(t)
			m.recordGUI("codex", installedCodex(oldCodex))
			m.recordLatest("codex", "", newCodex)
			calls := 0
			m.probeGUI = func(context.Context, string) (guiInfo, error) {
				calls++
				if calls == 1 {
					return guiInfo{}, nil
				}
				return installedCodex(newCodex), nil
			}
			if action == "launch" {
				// No credentials, so this cannot start a real desktop application.
				if err := m.launchGUI("codex", "", TestOrigin); err == nil || err.Error() != "请先接上这个助手" {
					t.Fatal(err)
				}
			} else if err := m.install(t.Context(), "codex", "update-gui", func(string) { t.Error("unexpected download") }); err != nil {
				t.Fatal(err)
			}
			if calls != 2 || m.state("codex").GUIVersion != newCodex {
				t.Fatal("did not discover external repair", calls)
			}
		})
	}
}

func TestWindowsRecheckStopsBeforeDownloadIfDesktopDisappearsOrBreaks(t *testing.T) {
	for _, broken := range []bool{true, false} {
		m := isolatedWindowsTools(t)
		m.recordGUI("codex", installedCodex(oldCodex))
		m.recordLatest("codex", "", newCodex)
		m.probeGUI = func(context.Context, string) (guiInfo, error) {
			if !broken {
				return guiInfo{}, nil
			}
			bad := installedCodex(oldCodex)
			bad.PackageStatus = "NeedsRemediation"
			return bad, nil
		}
		err := m.install(t.Context(), "codex", "update-gui", func(string) { t.Error("deployment should not begin") })
		s := m.state("codex")
		if err == nil || s.GUIInstalled != broken || s.GUIRegistrationIssue != broken || s.updatable("gui") ||
			(broken && !errors.Is(err, errGUIRegistration)) {
			t.Fatal("stale installed state was reused", s, err)
		}
	}
}

func TestManagedCLIEntryRequiresItsScript(t *testing.T) {
	m := isolatedWindowsTools(t)
	dir := filepath.Join(m.root, "codex")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "codex.js")
	entry := toolEntry{Program: filepath.Join(dir, "node.exe"), Args: []string{script}, Version: "0.178.0"}
	data, _ := json.Marshal(entry)
	for p, b := range map[string][]byte{entry.Program: {}, script: {}, m.receipt("codex"): data} {
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !m.cliReady("codex") {
		t.Fatal("complete entry not found")
	}
	if got, ok := m.cliLaunchEntry("codex"); !ok || got.Program != entry.Program || len(got.Args) != 1 || got.Args[0] != script {
		t.Fatal("launcher lost the verified entry")
	}
	if err := os.Remove(script); err != nil {
		t.Fatal(err)
	}
	restarted := newToolManager()
	if _, ok := m.cliLaunchEntry("codex"); ok || m.state("codex").CLIInstalled {
		t.Fatal("launch used an incomplete entry within the cache lifetime")
	}
	m = restarted
	m.goos = "windows"
	if m.cliReady("codex") || m.state("codex").CLIInstalled {
		t.Fatal("Node alone incorrectly counted as a working Codex CLI")
	}
	if _, result := m.readCLIVersion(t.Context(), "codex", true); result != cliMissing {
		t.Fatal("forced check ignored missing script", result)
	}
	// An invalid receipt cannot supply arguments to a fallback CLI.
	entry.Args = []string{filepath.Join(t.TempDir(), "old-entry.js")}
	data, _ = json.Marshal(entry)
	if err := os.WriteFile(m.receipt("codex"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if got, ok := m.readEntry("codex"); ok || got.Program != "" || len(got.Args) != 0 {
		t.Fatal("invalid launch parameters retained")
	}
}

func TestReturningFromRepairRechecksOnlyTheFailedRegistration(t *testing.T) {
	m := isolatedWindowsTools(t)
	m.recordGUI("codex", installedCodex(oldCodex))
	m.recordLatest("codex", "", newCodex)
	m.beginComponent("codex", "gui", newCodex)
	m.componentError("codex", "gui", processFailure("install", "appx", "0x80073CF6", errors.New("failed")))
	m.beginComponent("claude", "gui", "")
	m.guiProbed["codex"] = time.Now().Add(-6 * time.Second)
	m.probeGUI = func(ctx context.Context, agent string) (guiInfo, error) {
		if agent != "codex" {
			t.Error("another installation was running")
		}
		return installedCodex(newCodex), nil
	}
	done := make(chan string, 2)
	a := App{env: Env{GOOS: "windows", ToolSnapshot: m.snapshot,
		inspectGUIContext: func(ctx context.Context, agent string) {
			m.refreshGUI(ctx, agent)
			done <- agent
		}}}
	a.refreshRuntimeEvidence()
	select {
	case got := <-done:
		s := newToolManager().state("codex")
		if got != "codex" || s.GUIVersion != newCodex || s.GUIInstall.Failure != nil || s.GUIInstall.Phase != "rechecked" {
			t.Fatal("repaired package still reported as broken", got, s)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing local recheck")
	}
}

func TestWindowsRegistrationRequiresAnExplicitRetry(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	tool := ToolStatus{Agent: "codex", GUIAvailable: true, GUIInspected: true, CLIInstalled: true,
		CLIVersion: "0.178.0", LatestCLI: "0.179.0", LatestGUI: newCodex,
		GUIInstall: &ComponentStatus{Status: "failed", Failure: &InstallFailure{NativeCode: "0X80073CF6"}}}
	a.env.ToolSnapshot = func() []ToolStatus { return []ToolStatus{tool} }
	a.env.Running = func(string) bool { return false }
	a.env.guiRunning = func(string) bool { return false }
	installed := ""
	a.env.InstallDesktop = func(ctx context.Context, agent, component string, progress func(string)) error {
		installed = component
		return nil
	}
	if a.shouldAutoInstallGUI("codex") {
		t.Fatal("reconnecting should not retry a failed deployment")
	}
	tool.GUIInstalled, tool.GUIVersion = true, oldCodex
	if err := a.DesktopAction(DesktopRequest{Action: "install-suite", Agent: "codex"}); err != nil || len(a.installTaskSnapshot()) != 0 {
		t.Fatal("stale install retry started a suite installation", err)
	}
	for _, tc := range []struct{ mode, want string }{{"", "update-cli"}, {"gui", "update-gui"}} {
		if err := a.DesktopAction(DesktopRequest{Action: "update-tool", Agent: "codex", Mode: tc.mode}); err != nil {
			t.Fatal(err)
		}
		a.installMu.Lock()
		op := a.installations["codex"]
		a.installMu.Unlock()
		select {
		case <-op.done:
			if installed != tc.want {
				t.Fatal("wrong component", installed, tc.want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("update did not finish")
		}
	}
	tool.LatestCLI = tool.CLIVersion
	if err := a.DesktopAction(DesktopRequest{Action: "update-tool", Agent: "codex"}); err == nil {
		t.Fatal("batch should not repeat a failed registration")
	}
	tool.GUIInstall = &ComponentStatus{Status: "ready", Phase: "rechecked"}
	if err := a.DesktopAction(DesktopRequest{Action: "install-suite", Agent: "codex"}); err != nil {
		t.Fatal(err)
	}
	if tasks := a.installTaskSnapshot(); len(tasks) != 1 || tasks[0].Component != "update-gui" {
		t.Fatal("stale retry started an install over repaired components", tasks)
	}
}

func TestGUIInspectionErrorIsNotAnUninstallOrACleanUpdateCheck(t *testing.T) {
	m := isolatedWindowsTools(t)
	m.probeCLI = func(string) (toolEntry, cliProbe) { return toolEntry{}, cliMissing }
	m.recordGUI("codex", installedCodex(oldCodex))
	m.recordLatest("codex", "", newCodex)
	m.probeGUI = func(context.Context, string) (guiInfo, error) {
		return guiInfo{}, errors.New("private windows error")
	}
	if err := m.checkUpdates(t.Context()); !errors.Is(err, errGUIProbe) {
		t.Fatal("update check concealed inspection error", err)
	}
	codex, claude := m.state("codex"), m.state("claude")
	if !codex.GUIInstalled || codex.GUIVersion != oldCodex || codex.updatable("gui") ||
		!codex.needsGUIRecheck() || !claude.needsGUIRecheck() || claude.GUIInspected {
		t.Fatal("failed or missing first check treated as conclusive", codex, claude)
	}
	if newToolManager().state("codex").needsGUIRecheck() {
		t.Fatal("transient error persisted across restarts")
	}
	m.probeGUI = func(context.Context, string) (guiInfo, error) { return installedCodex(oldCodex), nil }
	m.refreshGUI(t.Context(), "codex")
	if s := m.state("codex"); s.needsGUIRecheck() || !s.updatable("gui") {
		t.Fatal("manual recheck did not recover", s)
	}
}

func TestGUIInspectionErrorOnlyAllowsMissingCLIInstallation(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	tool := ToolStatus{Agent: "codex", GUIAvailable: true, GUIInspected: true, GUIProbeFailed: true, CLIInstalled: true}
	a.env.ToolSnapshot = func() []ToolStatus { return []ToolStatus{tool} }
	a.env.InstallDesktop = func(ctx context.Context, agent, component string, progress func(string)) error {
		if agent != "codex" || component != "cli" {
			t.Errorf("unexpected deployment: %s %s", agent, component)
		}
		return nil
	}
	if a.shouldAutoInstallGUI("codex") {
		t.Fatal("automatic reinstall attempted after unavailable query")
	}
	for _, r := range []DesktopRequest{{Action: "install-suite", Agent: "codex"}, {Action: "update-tool", Agent: "codex", Mode: "gui"}} {
		if err := a.DesktopAction(r); !errors.Is(err, errGUIProbe) || len(a.installTaskSnapshot()) != 0 {
			t.Fatal("stale button bypassed the desktop check", err)
		}
	}
	tool.CLIInstalled = false
	if err := a.DesktopAction(DesktopRequest{Action: "install-suite", Agent: "codex"}); err != nil {
		t.Fatal(err)
	}
	a.installMu.Lock()
	op := a.installations["codex"]
	a.installMu.Unlock()
	if op == nil {
		t.Fatal("CLI was blocked by a desktop query")
	}
	select {
	case <-op.done:
		if op.state.Component != "cli" || op.state.Error != "" {
			t.Fatal(op.state)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("CLI did not finish")
	}
}

func TestGUIInspectionCancellationAndRunningInstall(t *testing.T) {
	m := isolatedWindowsTools(t)
	m.recordGUI("codex", installedCodex(oldCodex))
	m.forgetGUIProbe("codex")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	m.probeGUI = func(context.Context, string) (guiInfo, error) {
		calls++
		cancel()
		return guiInfo{}, nil
	}
	m.refreshGUI(ctx, "codex")
	if s := m.state("codex"); !s.GUIInstalled || s.needsGUIRecheck() || calls != 1 {
		t.Fatal(s, calls)
	}
	m.beginComponent("codex", "gui", newCodex)
	m.refreshGUI(t.Context(), "codex")
	if calls != 1 || !m.state("codex").GUIInstalled {
		t.Fatal("background query interfered with installer", calls)
	}
}

func TestGUIInspectionLaunchFailureHasRecoveryAndCannotOverwriteANewerResult(t *testing.T) {
	m := isolatedWindowsTools(t)
	m.recordGUI("codex", installedCodex(oldCodex))
	m.probeGUI = func(context.Context, string) (guiInfo, error) { return guiInfo{}, errors.New("unavailable") }
	if err := m.launchGUI("codex", "", TestOrigin); !errors.Is(err, errGUIProbe) {
		t.Fatal("expected lookup failure", err)
	}
	if s := m.state("codex"); !s.GUIInstalled || !s.GUIProbeFailed || s.GUIVersion != oldCodex {
		t.Fatal("transient failure not recoverable", s)
	}
	for _, fail := range []bool{true, false} {
		m.probeGUI = func(context.Context, string) (guiInfo, error) {
			// Another probe or the Store update finished before this one.
			m.recordGUI("codex", installedCodex(newCodex))
			if fail {
				return guiInfo{}, errors.New("stale query")
			}
			return installedCodex(oldCodex), nil
		}
		_ = m.launchGUI("codex", "", TestOrigin)
		if s := m.state("codex"); s.GUIVersion != newCodex || s.GUIProbeFailed {
			t.Fatal("old launch probe overwrote fresh information", s)
		}
	}
}

func TestBeta26RegistrationFailureDoesNotBlockLaunchOrRewriteConfig(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	m := newToolManager()
	if err := a.env.Write("codex", gw.URL, fakeKey); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(paths().CodexConfig())
	if err != nil {
		t.Fatal(err)
	}
	m.recordLatest("codex", "", newCodex)
	legacy := ComponentStatus{Status: "failed", Failure: &InstallFailure{Code: "installation", NativeCode: "0X80073CF6", Message: "安装未完成"}}
	data, _ := json.Marshal(legacy)
	if err := os.WriteFile(filepath.Join(m.root, "codex", "gui-status.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	m = newToolManager()
	m.goos = "windows"
	m.recordGUI("codex", installedCodex(oldCodex))
	s := newToolManager().state("codex")
	if s.GUIInstall.Operation != "update" || s.GUIInstall.TargetVersion != newCodex {
		t.Fatalf("legacy retry is not an update: %+v", s.GUIInstall)
	}
	a.env.ToolSnapshot = m.snapshot
	a.env.codexLaunchModel = paths().CodexLaunchModel
	launches := 0
	a.env.LaunchGUI = func(agent, secret, origin string) error {
		if agent != "codex" || secret != fakeKey {
			t.Fatal("wrong launch")
		}
		launches++
		return nil
	}
	a.env.InstallDesktop = func(context.Context, string, string, func(string)) error {
		t.Error("unexpected installation")
		return nil
	}
	if err := a.DesktopAction(DesktopRequest{Agent: "codex", Action: "launch-gui"}); err != nil || launches != 1 {
		t.Fatal("launch blocked", err)
	}
	after, err := os.ReadFile(paths().CodexConfig())
	if err != nil || string(after) != string(original) {
		t.Fatal("configuration changed")
	}
	m.recordGUI("codex", installedCodex(newCodex))
	if newToolManager().state("codex").GUIInstall.Failure != nil {
		t.Fatal("stale error after recovery")
	}
}
