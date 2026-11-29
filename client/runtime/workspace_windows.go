//go:build windows

package clientruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The CIM feature and service probes also work in a standard user session.
// Stopped trigger-start services are expected; check registration only.
const workspaceProbeScript = `
$ErrorActionPreference='Stop'
$f=Get-CimInstance Win32_OptionalFeature -Filter "Name='VirtualMachinePlatform'"
$boot=(Get-CimInstance Win32_OperatingSystem).LastBootUpTime.ToUniversalTime().Ticks.ToString()
$hyper=(Get-CimInstance Win32_ComputerSystem -ErrorAction SilentlyContinue).HypervisorPresent
$disabledServices=[System.Collections.Generic.List[string]]::new()
function Test-WorkspaceService([string]$name) {
 try {
  $svc=Get-Service -Name $name -ErrorAction Stop
  if ($svc.StartType -eq 'Disabled') { $disabledServices.Add($name) }
  return $true
 }
 catch { if ($_.FullyQualifiedErrorId -like 'NoServiceFoundForGivenName*') { return $false }; throw }
}
$v=Test-WorkspaceService vmcompute
$h=Test-WorkspaceService hns
$feature=0
if ($f) { $feature=[int]$f.InstallState }
$pending=$false
$principal=[Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
 $d=Get-WindowsOptionalFeature -Online -FeatureName VirtualMachinePlatform -ErrorAction SilentlyContinue
 $pending=$d.State -in @('EnablePending','DisablePending')
}
$r=@{Feature=$feature; VMCompute=$v; HNS=$h; Hypervisor=$hyper; Boot=$boot; Pending=$pending; DisabledServices=$disabledServices.ToArray()}
`

const workspaceEventScript = `
$r.EventIDs=@(Get-WinEvent -FilterHashtable @{LogName='Microsoft-Windows-Hyper-V-Compute-Admin';Level=2;StartTime=(Get-Date).AddDays(-1)} -MaxEvents 3 -ErrorAction SilentlyContinue | ForEach-Object { [int]$_.Id })
`

const enableWorkspaceFeature = `$ErrorActionPreference='Stop';try{Import-Module "$PSHOME\Modules\Dism\Dism.psd1" -ErrorAction Stop;$r=Dism\Enable-WindowsOptionalFeature -Online -FeatureName VirtualMachinePlatform -All -NoRestart;if($r.RestartNeeded){exit 42};exit 0}catch{exit 1}`

func (m *toolManager) windowsWorkspace(ctx context.Context, repair, diagnostics bool) (workspaceStatus, error) {
	script := workspaceProbeScript
	if diagnostics {
		script += workspaceEventScript
	}
	out, err := runToolCommand(ctx, powershell(), []string{"-NoProfile", "-NonInteractive", "-Command", script + "\n$r|ConvertTo-Json -Compress"}, nil, false)
	var p workspaceProbe
	if err != nil || json.Unmarshal([]byte(strings.TrimSpace(out)), &p) != nil {
		return workspaceStatus{"unknown", "无法读取 Windows 工作区组件状态，请联系设备管理员，再点「检查工作区」。"}, nil
	}
	marker := filepath.Join(m.root, "claude", "workspace-restart")
	data, _ := os.ReadFile(marker)
	status := classifyWorkspace(p, string(data))
	if diagnostics {
		status.Detail += " 在 Claude 的 Help → Troubleshooting → Show Logs 查看 supported-features-info.json。"
		if len(p.EventIDs) > 0 {
			status.Detail += fmt.Sprintf(" 最近一天的 Hyper-V Compute 错误事件编号 %v。", p.EventIDs)
		}
		m.diagnostic("claude", "gui", "workspace", "windows", status.Detail, nil)
	}
	if status.State == "ready" && len(data) > 0 {
		_ = os.Remove(marker)
	}
	if !repair || !status.canEnablePlatform() {
		return status, nil
	}
	// Only the fixed feature operation crosses UAC. No file, command or
	// parameter supplied by the renderer is executed with administrator rights.
	command := `$ErrorActionPreference='Stop';try{$p=Start-Process -FilePath "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe" -Verb RunAs -WindowStyle Hidden -Wait -PassThru -ArgumentList '-NoProfile -NonInteractive -EncodedCommand ` + encodePowerShell(enableWorkspaceFeature) + `';Write-Output $p.ExitCode}catch{exit 1}`
	out, err = runToolCommand(ctx, powershell(), []string{"-NoProfile", "-NonInteractive", "-Command", command}, nil, false)
	if err != nil || strings.TrimSpace(out) != "0" && strings.TrimSpace(out) != "42" {
		return status, errors.New("启用工作区组件未完成。请确认 Windows 管理员授权，或联系设备管理员。")
	}
	// Even if DISM reports no pending restart, the HCS services can require
	// a full Windows restart to finish registration.
	if strings.TrimSpace(out) == "0" {
		checked, checkErr := m.windowsWorkspace(ctx, false, false)
		if checkErr != nil || checked.State != "services" {
			return checked, checkErr
		}
	}

	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		return status, err
	}
	if err := writePrivateFile(marker, []byte(p.Boot)); err != nil {
		return status, err
	}
	return classifyWorkspace(p, p.Boot), nil
}
