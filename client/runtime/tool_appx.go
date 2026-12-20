package clientruntime

import (
	"context"
	_ "embed"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

var errGUIRegistration = errors.New("Windows 报告桌面版注册异常。请在 Windows 应用设置中选择“修复”，不要重置。")

// Store and direct-download releases of Claude can have different package
// families. A higher version alone does not make one an update for the other.
func checkAppxDeployment(current guiInfo, pkg msixIdentity, update bool, target string) (bool, error) {
	if current.registrationIssue() {
		return false, errGUIRegistration
	}
	if !update {
		return current.Path != "", nil
	}
	if current.Path == "" || current.Version == "" {
		return false, errGUIProbe
	}
	if err := checkAppxChannel(current, pkg); err != nil {
		return false, err
	}
	return versionMeetsTarget(current.Version, target), nil
}

func checkAppxChannel(current guiInfo, pkg msixIdentity) error {
	if current.External || !strings.EqualFold(current.PackageName, pkg.Name) || !strings.EqualFold(current.Publisher, pkg.Publisher) {
		if current.PackageName == "AnthropicPBC.Claude" && msixPublisherAllowed(current.Publisher, "claude") {
			return installFailure("channel", "verify", "msstore", "当前 Claude 来自 Microsoft Store，请在商店中更新。已保留原版。", nil)
		}
		return installFailure("channel", "verify", "appx", "桌面版与更新包的安装来源不一致，请从原渠道更新。已保留当前版本。", nil)
	}
	return nil
}

func (s ToolStatus) appxChannel() guiInfo {
	return guiInfo{PackageName: s.guiPackage.Name, Publisher: s.guiPackage.Publisher, External: s.GUIExternal}
}

// A failed deployment can race with the Store, or leave the previous package
// installed. Only a healthy registration at the intended version supersedes
// a registration/version error. A cached path never proves success.
func (m *toolManager) checkAppxResult(ctx context.Context, agent, target string, installErr error) error {
	var f *InstallFailure
	if !errors.As(installErr, &f) || f.Stage != "install" ||
		!slices.Contains([]string{"0X80073CF6", "0X80073CFB", "0X80073D06"}, f.NativeCode) {
		return installErr
	}
	info, err := m.probeDesktop(ctx, agent, true)
	if err != nil {
		return installErr
	}
	if info.Path != "" && (info.External || !msixIdentityAllowed(info.PackageName, agent) || !msixPublisherAllowed(info.Publisher, agent)) {
		return installErr
	}
	m.recordGUI(agent, info)
	if info.Path == "" || !strings.EqualFold(info.PackageStatus, "Ok") || info.Version == "" || !versionMeetsTarget(info.Version, target) {
		return installErr
	}
	return nil
}

func inspectGUIScript(names []string) string {
	quoted := "'" + strings.Join(names, "','") + "'"
	// Query failures must not be mistaken for an empty result. In particular
	// that would trigger another installation during a slow Store update.
	return `$ErrorActionPreference='Stop'
$p=@(foreach($n in @(` + quoted + `)){Get-AppxPackage -Name $n -ErrorAction Stop}) |
  Sort-Object -Property @{Expression={[string]$_.Status -eq 'Ok'};Descending=$true},@{Expression={[version]$_.Version};Descending=$true} |
  Select-Object -First 1
if($p){
  $m=Get-AppxPackageManifest $p
  $apps=@($m.Package.Applications.Application | Where-Object {$_.Id -and $_.Executable -like '*.exe' -and $_.VisualElements.AppListEntry -ne 'none'})
  $main=if($p.Name -eq 'OpenAI.Codex'){'(?:Codex|ChatGPT)'}else{'Claude'}
  $a=$apps | Where-Object {$_.Executable -match ('(?:^|[\\/])'+$main+'\.exe$')} | Select-Object -First 1
  if (!$a -and $apps.Count -eq 1) { $a=$apps[0] }
  if (!$a.Id -or !$p.InstallLocation -or !$p.PackageFamilyName) { throw 'Invalid desktop manifest' }
  @{path=(Join-Path $p.InstallLocation $a.Executable);version=$p.Version.ToString();family=$p.PackageFamilyName;appId=$a.Id;
    packageName=$p.Name;publisher=$p.Publisher;packageStatus=[string]$p.Status} | ConvertTo-Json -Compress
}`
}

func appxNeedsElevation(output string) bool {
	if aliasAccessDenied(output) {
		// Windows reached registration but rejected this alias. Running
		// the whole package again as admin does not diagnose its DACL.
		return false
	}
	lower := strings.ToLower(output)
	return strings.Contains(lower, "requires elevation") ||
		strings.Contains(lower, "requires administrator privileges") ||
		strings.Contains(lower, "0x80073d28")
}

const appxExtensionExpr = `windows\.(?:firewallRules|service|appExecutionAlias|appExtension|protocol|fileTypeAssociation|startupTask|comServer|fileExplorerContextMenus|appUriHandler|repositoryExtension|fullTrustProcess)`

// Windows PowerShell formats ErrorRecords for a console, wrapping and sometimes
// dropping the inner HRESULT. Use the exception directly for both deployment
// attempts. Only emit codes, extension categories and the deployment ActivityId.
// Never forward the exception text, package paths or event messages.
const appxCapture = `
  $record = $_
  $text = [string]$record.Exception.Message + ' ' + [string]$record.ErrorDetails.Message
  $inner = $record.Exception.InnerException
  for ($i = 0; $inner -and $i -lt 4; $i++) {
    $text += ' ' + $inner.Message + (' 0x{0:X8}' -f $inner.HResult)
    $inner = $inner.InnerException
  }
  if ($record.Exception.HResult) { $text += (' 0x{0:X8}' -f $record.Exception.HResult) }
  $msg = ([regex]::Matches($text,'(?i)\b(?:0x[0-9a-f]{8}|` + appxExtensionExpr + `)\b') | ForEach-Object { $_.Value } | Select-Object -Unique -First 20) -join ' '
  if ($text -match '(?i)requires elevation|requires administrator privileges') { $msg += ' requires elevation' }
  $activity = [string]$record.Exception.ActivityId
  if ((!$activity -or $activity -eq [guid]::Empty.ToString()) -and $text -match '(?i)Activity\s*Id[\s\]:={-]*([a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12})') { $activity = $Matches[1] }
  if ($activity -match '^[a-fA-F0-9]{8}(?:-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}$') { $msg += ' ActivityId=' + $activity }
`

const currentUserAppxScript = `$ErrorActionPreference='Stop'
try { Add-AppxPackage -Path $env:JIESHANGAI_MSIX -ErrorAction Stop }
catch {` + appxCapture + `
  Write-Output ('JIESHANGAI_APPX_USER: ' + $msg)
  exit 3
}
`

// No unscoped Get-AppxLog: that would return another application's latest
// deployment. Look up this ActivityId under the original user, never via UAC.
const appxLogScript = `
$ErrorActionPreference='Stop'
$events = Get-AppxLog -ActivityId $env:JIESHANGAI_APPX_ACTIVITY -ErrorAction Stop
foreach ($ev in $events) {
  if ($null -eq $ev.Level -or $ev.Level -in 1,2,3,'Error','Warning') {
    $fields = @([regex]::Matches([string]$ev.Message,'(?i)\b(?:0x[0-9a-f]{8}|` + appxExtensionExpr + `)\b') | ForEach-Object { $_.Value } | Select-Object -Unique -First 20)
    if ($fields.Count) { Write-Output ($fields -join ' ') }
  }
}
`

var appxActivityPattern = regexp.MustCompile(`(?i)\bActivityId=([a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12})\b`)
var appxExtensionPattern = regexp.MustCompile(`(?i)\b` + appxExtensionExpr + `\b`)
var aliasExtensionPattern = regexp.MustCompile(`(?i)\bwindows\.appExecutionAlias\b`)
var accessDeniedPattern = regexp.MustCompile(`(?i)\b0x80070005\b`)

// Preserve event boundaries. A different extension may be the one denied.
func aliasAccessDenied(output string) bool {
	for _, line := range strings.Split(output, "\n") {
		if aliasExtensionPattern.MatchString(line) && accessDeniedPattern.MatchString(line) {
			return true
		}
	}
	return false
}

//go:embed repair/alias_access.ps1
var aliasAccessScript string

const accessStateExpr = "entries|no-both|no-system|no-admins|unknown|skipped|missing"

var aliasAccessRecord = regexp.MustCompile("^JAIACL (" + accessStateExpr + ") (" + accessStateExpr + ") (user-only|" + accessStateExpr + ")$")

// Only run after an app execution alias failed in this deployment. The
// absence of an allow entry is a support clue, never authorization to edit it.
func (f *InstallFailure) checkAliasAccess(ctx context.Context, query func(context.Context) (string, error)) {
	if !f.AppxAliasDenied || ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	f.AppxParentAccess, f.AppxAliasAccess, f.AppxProfileAccess = "unknown", "unknown", "unknown"
	if out, err := query(ctx); err == nil && ctx.Err() == nil {
		if p := aliasAccessRecord.FindStringSubmatch(strings.TrimSpace(out)); p != nil {
			f.AppxParentAccess, f.AppxAliasAccess, f.AppxProfileAccess = p[1], p[2], p[3]
		}
	}
}

func withAppxEvents(ctx context.Context, output string, lookup func(context.Context, string) (string, error)) string {
	id := appxActivityPattern.FindStringSubmatch(output)
	if len(id) < 2 || id[1] == "00000000-0000-0000-0000-000000000000" || ctx.Err() != nil ||
		(!strings.Contains(strings.ToUpper(output), "0X80073CF6") && !accessDeniedPattern.MatchString(output)) {
		return output
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if events, err := lookup(ctx, id[1]); err == nil && ctx.Err() == nil {
		output += "\n" + events
	}
	return output
}

func (f *InstallFailure) registrationFailure(output string) {
	f.Code = "registration"
	f.Message = "Windows 未能注册桌面版。请先重启电脑，再重试一次。若仍失败，请复制问题报告。"
	f.AppxExtension = strings.ToLower(appxExtensionPattern.FindString(output))
	switch f.AppxExtension {
	case "windows.firewallrules":
		f.Message = "Windows 未能注册桌面版的防火墙规则。请让管理员检查防火墙服务是否正常。"
	case "windows.service":
		f.Message = "Windows 未能注册桌面版的系统服务。请复制问题报告，请管理员核对服务状态。"
	case "windows.appexecutionalias":
		f.Message = "Windows 未能注册桌面版的启动别名。请在系统设置中检查“应用执行别名”。"
	}
	for _, code := range nativeCodePattern.FindAllString(strings.ToUpper(output), -1) {
		// PowerShell can also report a generic CLR exception wrapper.
		if code == f.NativeCode || code == "0X00000000" || code == "0X80131500" || code == "0X80131501" || slices.Contains(f.AppxCodes, code) {
			continue
		}
		f.AppxCodes = append(f.AppxCodes, code)
		if len(f.AppxCodes) == 6 {
			break
		}
	}
	for _, code := range f.AppxCodes {
		switch code {
		case "0X80073D02", "0X80070020", "0X80070021":
			f.Code, f.Message, f.Retryable = "busy", "桌面版文件正在使用。请保存任务，完全退出桌面版后再试。", true
		case "0X80070070", "0X80073CF4":
			f.Code, f.Message = "disk", "系统磁盘空间不足，请释放空间后重试。"
		case "0X80073D01", "0X80073CFF":
			f.Code, f.Message = "policy", "Windows 安装策略阻止了注册，请联系系统管理员。"
		case "0X80070005":
			f.Code, f.Message = "permission", "Windows 拒绝了桌面版注册请求。请复制问题报告，请管理员核对权限。"
		case "0X80073D28":
			f.Code, f.Message = "permission", "此应用包需要管理员权限。请联系管理员从原渠道修复桌面版。"
		case "0X80070422":
			f.Code, f.Message = "service", "Windows 注册所需的服务已被禁用。请联系管理员检查系统服务。"
		case "0X80073CF3":
			f.Code, f.Message = "dependency", "Windows 检测到应用依赖或版本冲突。请复制问题报告。"
		default:
			continue
		}
		return
	}
}

// Persist the classification only. Raw shell output can contain a user
// path, a deployment ID, or details about an unrelated system component.
func (f *InstallFailure) appxDiagnostic() string {
	return strings.TrimSpace(strings.Join([]string{f.NativeCode, strings.Join(f.AppxCodes, " "), f.AppxExtension}, " "))
}
