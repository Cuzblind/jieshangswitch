package clientruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// Use the exact PS5-compatible script under a fake local AppX environment.
// No live package lookup, launch or deployment occurs, even on Windows CI.
func TestWindowsRegistrationPowerShell(t *testing.T) {
	fixture, err := os.ReadFile("testdata/registration_fixture.ps1")
	if err != nil {
		t.Fatal(err)
	}
	for _, disallowed := range []string{"remove-appx", "reset-appx", "-allusers", "-force", "-verb", "stop-process", "invoke-expression", "invoke-webrequest", "get-content", "set-item"} {
		if strings.Contains(strings.ToLower(registrationScript), disallowed) {
			t.Fatal("unexpected action", disallowed)
		}
	}
	cases := []struct {
		app, test, mode, expected, want string
		deploys, opens                  int
	}{
		{"codex", "normal", "check", "", "ok", 0, 0},
		{"codex", "normal", "repair", "", "ok", 0, 0},
		{"codex", "legacy", "open", "", "opened", 0, 1},
		{"codex", "open", "open", "", "opened", 0, 1},
		{"codex", "need", "check", "", "issue", 0, 0},
		{"codex", "repair", "repair", codexReceipt, "repaired", 1, 0},
		{"claude", "store", "repair", "", "repaired", 1, 0},
		{"claude", "direct", "repair", "", "repaired", 1, 0},
		{"claude", "ambiguous", "repair", "", "unverified", 0, 0},
		{"codex", "noTile", "repair", "", "repaired", 1, 0},
		{"codex", "shell", "repair", "", "ok", 0, 0},
		{"codex", "temporary", "repair", "", "ok", 0, 0},
		{"codex", "hidden", "repair", "", "unknown", 0, 0},
		{"codex", "noList", "repair", "", "unknown", 0, 0},
		{"codex", "startFailure", "repair", "", "unknown", 0, 0},
		{"codex", "running", "repair", "", "busy", 0, 0},
		{"codex", "noProcesses", "repair", "", "unknown", 0, 0},
		{"codex", "emptyProcesses", "repair", "", "unknown", 0, 0},
		{"codex", "startsDuring", "repair", "", "busy", 0, 0},
		{"codex", "swap", "repair", "", "changed", 0, 0},
		{"codex", "selfHeal", "repair", "", "changed", 0, 0},
		{"codex", "different", "repair", "other", "changed", 0, 0},
		{"codex", "movedBeforeConfirm", "repair", codexReceipt, "changed", 0, 0},
		{"codex", "afterSwap", "repair", "", "pending", 1, 0},
		{"codex", "move", "repair", "", "pending", 1, 0},
		{"codex", "pending", "repair", "", "pending", 1, 0},
		{"codex", "multiple", "repair", "", "multiple", 0, 0},
		{"codex", "missing", "repair", "", "missing", 0, 0},
		{"codex", "disabled", "repair", "", "system", 0, 0},
		{"codex", "foreign", "repair", "", "unverified", 0, 0},
		{"codex", "path", "repair", "", "unverified", 0, 0},
		{"codex", "dev", "repair", "", "unverified", 0, 0},
		{"codex", "staged", "repair", "", "unverified", 0, 0},
		{"codex", "framework", "repair", "", "unverified", 0, 0},
		{"codex", "resource", "repair", "", "unverified", 0, 0},
		{"codex", "wrongManifest", "repair", "", "unverified", 0, 0},
		{"codex", "noManifest", "repair", "", "unknown", 0, 0},
		{"codex", "helper", "repair", "", "unverified", 0, 0},
		{"codex", "badId", "repair", "", "unverified", 0, 0},
		{"codex", "query", "repair", "", "unknown", 0, 0},
		{"codex", "fail", "repair", "", "failed", 1, 0},
		{"other", "repair", "repair", "", "unverified", 0, 0},
		{"codex", "unsupported", "update", "", "unverified", 0, 0},
	}
	var casesPS strings.Builder
	for _, tc := range cases {
		fmt.Fprintf(&casesPS, "'%s|%s|%s|%s',", tc.app, tc.test, tc.mode, tc.expected)
	}
	// Use a single PowerShell process to keep the cross-platform check quick.
	body := `
$ErrorActionPreference='Stop'
$fixtureBlock = {
` + string(fixture) + `
}
$registrationBlock = {
` + registrationScript + `
}
foreach ($row in @(` + strings.TrimSuffix(casesPS.String(), ",") + `)) {
  $env:JAI_REG_APP,$env:JAI_REG_TEST,$env:JAI_REG_MODE,$env:JAI_REG_EXPECTED = $row.Split('|')
  . $fixtureBlock
  if ((Get-Command Add-AppxPackage).CommandType -ne 'Function' -or (Get-Command Start-Process).CommandType -ne 'Function') {throw 'mocks missing'}
  $record = . $registrationBlock
  Write-Output ($record+' '+$deploys+' '+$opens)
}
`
	out := runAppxFixture(t, body, 0)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != len(cases) || strings.Contains(out, "PRIVATE") {
		t.Fatalf("unsafe or unexpected output: %s", out)
	}
	for i, tc := range cases {
		t.Run(tc.test, func(t *testing.T) {
			p := strings.Fields(lines[i])
			if len(p) != 7 || p[0] != "JAI" || p[1] != tc.want || p[5] != fmt.Sprint(tc.deploys) || p[6] != fmt.Sprint(tc.opens) {
				t.Fatal("wrong scope or result", lines[i])
			}
			if tc.want == "failed" && p[3] != "0x80073CF6,0x80070005" {
				t.Fatal("missing code", p[3])
			}
			if tc.mode != "open" && validAgent(tc.app) {
				expected := tc.expected
				if tc.want == "repaired" && expected == "" {
					expected = p[4]
				}
				r := parseRegistration(tc.app, expected, strings.Join(p[:5], " "))
				if r.state != tc.want {
					t.Fatal("engine and script disagree", r, lines[i])
				}
			}
		})
	}
}

const codexReceipt = "OpenAI.Codex_26.1209.5187.0_x64__abcdefghijklm!App!CP"

func checkedCodex() guiInfo {
	info := installedCodex(oldCodex)
	info.Family = "OpenAI.Codex_abcdefghijklm"
	info.Path = `C:\Program Files\WindowsApps\OpenAI.Codex_26.1209.5187.0_x64__abcdefghijklm\app\ChatGPT.exe`
	return info
}

func TestRegistrationDeclinesConcurrentInstallAndDiscardsConsent(t *testing.T) {
	a := App{env: Env{GOOS: "windows", registration: func(context.Context, string, string) registrationResult {
		t.Fatal("overlapped with installation or reused consent")
		return registrationResult{}
	}}}
	a.setView(registrationView("codex", registrationResult{state: "issue", target: codexReceipt}))
	_, op, err := a.beginInstall("codex")
	if err != nil {
		t.Fatal(err)
	}
	defer op.cancel()
	req := DesktopRequest{Action: "check-registration", Agent: "codex", Confirm: true}
	if err = a.DesktopAction(req); err != nil || a.getView().Screen != "notice" {
		t.Fatal("missing busy state", err)
	}
	op.state.Busy = false
	if err = a.DesktopAction(req); err == nil {
		t.Fatal("replayed confirmation")
	}
}

func TestRegistrationReportsSpecificPerUserErrors(t *testing.T) {
	for codes, message := range map[string]string{
		"0x80070005": "拒绝", "0X80073CF6,0x80070422": "服务", "0x80073CF4": "空间",
		"0X80073D28": "原渠道修复",
		"0x80073D02": "正在使用", "0x80073CF6": "未能修复", "-": "未能修复",
	} {
		v := registrationView("codex", registrationResult{state: "failed", codes: codes})
		if v.Screen != "notice" || v.Action != "open-app-repair" || !strings.Contains(v.Line, message) ||
			strings.Contains(v.Line, "管理员授权") || (codes != "-" && !strings.Contains(v.Note, strings.Split(codes, ",")[0])) {
			t.Fatal(codes, v)
		}
	}
}

func TestRegistrationSettingsDoesNotRepeatThePreviousPrompt(t *testing.T) {
	var fail bool
	a := App{env: Env{GOOS: "windows", Open: func(s string) error {
		if s != "ms-settings:appsfeatures" {
			t.Fatal("unexpected destination")
		}
		if fail {
			return fmt.Errorf("settings unavailable")
		}
		return nil
	}}}
	a.setView(registrationView("codex", registrationResult{state: "failed"}))
	req := DesktopRequest{Agent: "codex", Action: "open-app-repair"}
	fail = true
	if err := a.DesktopAction(req); err == nil || a.getView().Screen != "notice" {
		t.Fatal("lost retry after settings failed")
	}
	fail = false
	if err := a.DesktopAction(req); err != nil || a.getView().Screen != "home" {
		t.Fatal("stale notice after opening settings", err)
	}
}

func TestRegistrationConfirmationIsBoundAndSingleUse(t *testing.T) {
	calls, repairs := 0, 0
	a := App{env: Env{GOOS: "windows", registration: func(ctx context.Context, agent, expected string) registrationResult {
		calls++
		if _, ok := ctx.Deadline(); !ok || agent != "codex" {
			t.Fatal("invalid scope")
		}
		if expected != "" {
			if expected != codexReceipt {
				t.Fatal(expected)
			}
			repairs++
			return registrationResult{state: "repaired", version: oldCodex, target: expected}
		}
		return registrationResult{state: "issue", version: oldCodex, target: codexReceipt}
	}}}
	check := DesktopRequest{Action: "check-registration", Agent: "codex"}
	confirm := check
	confirm.Confirm = true
	if err := a.DesktopAction(confirm); err == nil || calls != 0 {
		t.Fatal("unprompted repair")
	}
	for _, reason := range []string{"dismissed", "expired", "different", "valid"} {
		if err := a.DesktopAction(check); err != nil {
			t.Fatal(err)
		}
		v := a.getView()
		data, _ := json.Marshal(v)
		if v.Screen != "confirm" || !strings.Contains(v.Line, oldCodex) || strings.Contains(string(data), codexReceipt) {
			t.Fatal("confirmation leak", string(data))
		}
		req := confirm
		switch reason {
		case "dismissed":
			if err := a.DesktopAction(DesktopRequest{Action: "home"}); err != nil {
				t.Fatal(err)
			}
		case "expired":
			v.registration.until = time.Now().Add(-time.Minute)
		case "different":
			req.Agent = "claude"
		}
		err := a.DesktopAction(req)
		if reason != "valid" {
			if err == nil || repairs != 0 {
				t.Fatal("stale confirmation", reason)
			}
			continue
		}
		if err != nil || a.getView().Screen != "done" || repairs != 1 {
			t.Fatal(err, repairs)
		}
		if err = a.DesktopAction(req); err == nil || repairs != 1 {
			t.Fatal("confirmation reused")
		}
	}
	a.env.GOOS = "darwin"
	if err := a.DesktopAction(check); err == nil || calls != 5 {
		t.Fatal("ran outside Windows", calls)
	}
}

func TestRegistrationOnlyConfirmsMatchingHealthyPackage(t *testing.T) {
	raw := "JAI repaired " + oldCodex + " - " + codexReceipt
	r := parseRegistration("codex", codexReceipt, raw)
	info := checkedCodex()
	if r.state != "repaired" || !r.matches("codex", info) {
		t.Fatal(r, info)
	}
	for _, change := range []func(*guiInfo){
		func(i *guiInfo) { i.AppID = "Other" },
		func(i *guiInfo) { i.Family = "OpenAI.Codex_odd" },
		func(i *guiInfo) { i.Family = "abcdefghijklm" },
		func(i *guiInfo) { i.Path = "D" + i.Path[1:] },
		func(i *guiInfo) { i.Path = strings.Replace(i.Path, `Program Files\`, "", 1) },
		func(i *guiInfo) { i.Path = strings.Replace(i.Path, "_x64__", "_arm64__", 1) },
		func(i *guiInfo) { i.Publisher = "PRIVATE" },
		func(i *guiInfo) { i.Version = newCodex },
		func(i *guiInfo) { i.PackageStatus = "NeedsRemediation" },
		func(i *guiInfo) { i.External = true },
	} {
		altered := info
		change(&altered)
		if r.matches("codex", altered) {
			t.Fatal("incorrect success", altered)
		}
	}
	for _, bad := range []string{raw + " PRIVATE", raw + "\nerror", "JAI repaired " + oldCodex + " - -", "JAI failed - PRIVATE -", "JAI ok - - -",
		strings.Replace(raw, "x64__", "other__", 1), raw + "!App", strings.TrimSuffix(raw, "!CP"), strings.Replace(raw, "abcdefghijklm", "abc", 1)} {
		if got := parseRegistration("codex", codexReceipt, bad); got.state != "unknown" {
			t.Fatal("unvalidated response", got)
		}
	}
	if parseRegistration("claude", codexReceipt, raw).state != "unknown" || parseRegistration("codex", "", raw).state != "unknown" ||
		parseRegistration("codex", "other", raw).state != "changed" {
		t.Fatal("unchecked target")
	}
}

func TestRegistrationReadbackPreservesThePreviousVersionAndOtherComponents(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		accepted     bool
	}{
		{"failed-install", "", true},
		{"failed-upgrade", newCodex, true},
		{"changed-after-repair", newCodex, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := isolatedWindowsTools(t)
			before := checkedCodex()
			before.PackageStatus = "NeedsRemediation"
			m.recordGUI("codex", before)
			m.recordLatest("codex", "", newCodex)
			m.beginComponent("codex", "gui", tc.target)
			m.componentError("codex", "gui", processFailure("install", "mirror", "0x80073CF6", fmt.Errorf("failed")))
			m.beginComponent("codex", "cli", "0.179.0")
			m.componentError("codex", "cli", fmt.Errorf("separate failure"))
			m.probeGUI = func(context.Context, string) (guiInfo, error) {
				after := checkedCodex()
				if !tc.accepted {
					after.Path = "D" + after.Path[1:]
				}
				return after, nil
			}
			calls := 0
			check := func(ctx context.Context, agent, expected string) (string, error) {
				calls++
				if agent != "codex" || calls > 2 {
					t.Fatal("wrong check", agent, calls)
				}
				if calls == 1 && expected == "" {
					return "JAI issue " + oldCodex + " - " + codexReceipt, nil
				}
				if calls != 2 || expected != codexReceipt {
					t.Fatal("wrong confirmation", expected)
				}
				return "JAI repaired " + oldCodex + " - " + codexReceipt, nil
			}
			a := App{env: Env{GOOS: "windows", registration: func(ctx context.Context, agent, expected string) registrationResult {
				return m.checkRegistrationWith(ctx, agent, expected, check)
			}}}
			req := DesktopRequest{Action: "check-registration", Agent: "codex"}
			if err := a.DesktopAction(req); err != nil || a.getView().Screen != "confirm" || calls != 1 {
				t.Fatal("no consent", err)
			}
			req.Confirm = true
			if err := a.DesktopAction(req); err != nil || (a.getView().Screen == "done") != tc.accepted || calls != 2 {
				t.Fatal(err, a.getView(), calls)
			}
			s := newToolManager().state("codex")
			if !s.GUIInstalled || s.GUIRegistrationIssue == tc.accepted || s.GUIVersion != oldCodex ||
				s.CLIInstall == nil || s.CLIInstall.Failure == nil || s.GUIInstall == nil {
				t.Fatal("incorrect state after restart", s)
			}
			if (s.GUIInstall.Failure == nil) != (tc.target == "" && tc.accepted) || s.GUIInstall.TargetVersion != tc.target {
				t.Fatal("failed update reported as complete", s.GUIInstall)
			}
		})
	}
}

func TestRegistrationCheckExcludesActiveDeployment(t *testing.T) {
	m := isolatedWindowsTools(t)
	never := func(context.Context, string, string) (string, error) {
		t.Fatal("should not execute PowerShell")
		return "", nil
	}
	m.guiMu.Lock()
	got := m.checkRegistrationWith(t.Context(), "claude", "", never)
	m.guiMu.Unlock()
	if got.state != "busy" {
		t.Fatal(got)
	}
	m.beginComponent("codex", "gui", newCodex)
	if got := m.checkRegistrationWith(t.Context(), "codex", "", never); got.state != "busy" {
		t.Fatal(got)
	}
	if got := m.checkRegistrationWith(t.Context(), "other", "", never); got.state != "unknown" {
		t.Fatal(got)
	}
}
