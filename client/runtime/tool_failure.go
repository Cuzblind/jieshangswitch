package clientruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// InstallFailure crosses the desktop boundary; Cause and raw process output never do.
type InstallFailure struct {
	Code              string   `json:"code"`
	Stage             string   `json:"stage"`
	Source            string   `json:"source,omitempty"`
	NativeCode        string   `json:"nativeCode,omitempty"`
	AppxCodes         []string `json:"appxCodes,omitempty"`
	AppxExtension     string   `json:"appxExtension,omitempty"`
	AppxAliasDenied   bool     `json:"appxAliasDenied,omitempty"`
	AppxParentAccess  string   `json:"appxParentAccess,omitempty"`
	AppxProfileAccess string   `json:"appxProfileAccess,omitempty"`
	AppxAliasAccess   string   `json:"appxAliasAccess,omitempty"`
	Message           string   `json:"message"`
	Detail            string   `json:"detail,omitempty"`
	Retryable         bool     `json:"retryable"`
	Cause             error    `json:"-"`
}

func (e *InstallFailure) Error() string { return e.Message }
func (e *InstallFailure) Unwrap() error { return e.Cause }
func installFailure(code, stage, source, message string, cause error) *InstallFailure {
	return &InstallFailure{Code: code, Stage: stage, Source: source, Message: message, Retryable: code == "network" || code == "dependency" || code == "busy" || code == "npm", Cause: cause}
}

var nativeCodePattern = regexp.MustCompile(`(?i)0x[0-9a-f]{8}`)
var appxErrorMarker = regexp.MustCompile(`(?i)jieshangai_appx_error`)

// elevatedWrongAccountExit means UAC was satisfied by a different account.
const elevatedWrongAccountExit = 5

func processFailure(stage, source, output string, err error) *InstallFailure {
	native := strings.ToUpper(nativeCodePattern.FindString(output))
	if native == "" {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			native = fmt.Sprintf("0x%08X", uint32(exit.ExitCode()))
		}
	}
	// A native code after the JIESHANGAI_APPX_ERROR marker is the elevated
	// Add-AppxPackage's real result; anything before it belongs to the
	// per-user attempt that elevation already superseded. Field (Win10
	// beta.5): a stale per-user 0x80073D28 masked the elevated disk-full
	// 0x80073CF4/0x80070070, so the UI demanded admin authorization while the
	// actual problem was a full system disk.
	elevatedCode := ""
	if loc := appxErrorMarker.FindStringIndex(output); loc != nil {
		output = output[loc[0]:]
		if after := nativeCodePattern.FindString(output); after != "" {
			elevatedCode = strings.ToUpper(after)
			native = elevatedCode
		}
	}
	code, message := "installation", "安装未完成，请复制安装诊断查看具体原因。"
	lower := strings.ToLower(output)
	// Some localized messages print the inner cause before the outer HRESULT.
	// Only apply this to our own deployment record after discarding any earlier
	// unelevated attempt. Keep independent signature/trust failures intact.
	if stage == "install" && (elevatedCode != "" || strings.Contains(lower, "jieshangai_appx_user:")) &&
		strings.Contains(lower, "0x80073cf6") && native != "0X800B0109" && native != "0X800B0100" {
		native = "0X80073CF6"
	}
	if strings.Contains(lower, "jieshangai_elevation_failed") && elevatedCode == "" {
		// Dismissed UAC prompt (or the elevation host died before
		// Add-AppxPackage could run): the retry hint is the useful message.
		// When the elevated run did report a code, that code classifies below
		// instead — elevation already happened, so "needs authorization" would
		// be wrong.
		code, message = "permission", "桌面版需要 Windows 管理员授权；如果已拒绝授权，可以点击重试。"
	}
	if strings.Contains(lower, fmt.Sprintf("jieshangai_elevation_failed exit=%d", elevatedWrongAccountExit)) {
		code, message = "permission", "请用当前 Windows 账号本身的管理员权限确认；输入其他管理员账号时，桌面版不会装给当前账号。"
	}
	// Classify from the native code — including the elevated one, which is
	// more specific than any marker — when nothing more specific was detected.
	if code == "installation" || elevatedCode != "" {
		switch native {
		case "0X80070005":
			code, message = "permission", "Windows 拒绝访问。请复制问题报告，核对安装目录权限和系统策略。"
		case "0X80073D28", "0X8A150019":
			code, message = "permission", "桌面版需要 Windows 管理员授权。"
		case "0X800704C7", "0X8A150005", "0X8A150077":
			code, message = "cancelled", "系统授权或安装已取消，已完成的组件会保留。"
		case "0X80073CF3", "0X8A15004C":
			code, message = "dependency", "Windows 报告依赖、架构或版本冲突；请查看安装诊断中的具体要求。"
		case "0X80073CFD", "0X80073D10", "0X8A150010":
			code, message = "unsupported", "这个官方桌面包不支持当前 Windows 版本或架构。"
		case "0X80073D02":
			code, message = "busy", "请先保存任务并退出正在运行的桌面版，再继续安装。"
		case "0X80073D01", "0X80073CFF", "0X8A15001B", "0X8A15001C", "0X8A15003A":
			code, message = "policy", "Windows 安装策略阻止了此应用，请联系系统管理员；不会自动绕过策略。"
		case "0X80073CF4", "0X80070070":
			code, message = "disk", "系统磁盘空间不足，请释放空间后重试。"
		case "0X800B0109", "0X800B0100", "0X8A150011", "0X8A15002D":
			code, message = "signature", "官方安装包签名或证书验证未通过，已停止安装。"
		case "0X80072EE7", "0X80072EE2", "0X80072EFD", "0X8A150008", "0X8A15000F", "0X8A150012", "0X8A150045", "0X8A15006D":
			code, message = "network", "当前安装渠道暂不可达。"
		case "0XC000001D":
			code, message = "cpu", "启动遇到不支持的 CPU 指令，请检查虚拟机 CPU 能力。"
		case "0XC0000135", "0XC000007B":
			code, message = "runtime", "命令行启动失败，Windows 报告运行库缺失或架构不匹配。"
		}
	}
	if strings.Contains(lower, "lookup ") || strings.Contains(lower, "no such host") {
		code, message = "dns", "无法解析下载域名，请检查网络 DNS。"
	}
	if stage == "npm" && code == "installation" {
		code, message = "npm", "命令行安装失败；请复制安装诊断，查看 npm 的实际错误。"
		switch {
		case strings.Contains(lower, "enospc"):
			code, message = "disk", "命令行安装空间不足，请释放磁盘空间后重试。"
		case strings.Contains(lower, "eacces"), strings.Contains(lower, "eperm"):
			code, message = "filesystem", "命令行安装目录被占用或拒绝访问，请查看安装诊断。"
		case strings.Contains(lower, "enotfound"), strings.Contains(lower, "etimedout"), strings.Contains(lower, "econnreset"), strings.Contains(lower, "econnrefused"):
			if source == "official" {
				code, message = "network", "官方 npm 源连接失败，请检查网络后重试。"
			} else {
				code, message = "network", "国内 npm 镜像连接失败，可恢复下载后重试。"
			}
		case strings.Contains(lower, "certificate"), strings.Contains(lower, "unable_to_verify"):
			code, message = "tls", "下载证书验证失败，请检查系统时间和网络证书。"
		}
	}
	f := installFailure(code, stage, source, message, err)
	f.NativeCode = native
	if stage == "install" && native == "0X80073CF6" && code == "installation" {
		f.registrationFailure(output)
	}
	if stage == "install" && (native == "0X80073CF6" || native == "0X80070005") && aliasAccessDenied(output) {
		f.Code, f.Retryable = "permission", false
		f.AppxExtension, f.AppxAliasDenied = "windows.appexecutionalias", true
		f.Message = "Windows 拒绝创建应用的命令行别名。请复制问题报告给客服，核对目录权限后再试。"
	}
	// Start-Process -Verb RunAs returns exit code 1 when the user dismisses
	// the elevation prompt. A later retry can legitimately succeed.
	if strings.Contains(lower, "jieshangai_elevation_failed") && !f.AppxAliasDenied {
		f.Retryable = true
	}
	return f
}

// Switching CDNs or starting a second installer cannot fix a local write.
func localTransferFailure(err error) bool {
	var f *InstallFailure
	return errors.As(err, &f) && (f.Code == "disk" || f.Code == "filesystem" || f.Code == "permission")
}

func storageFailure(stage string, err error) *InstallFailure {
	const source = "local"
	switch {
	case errors.Is(err, syscall.ENOSPC), runtime.GOOS == "windows" && (errors.Is(err, syscall.Errno(112)) || errors.Is(err, syscall.Errno(39))):
		return installFailure("disk", stage, source, "磁盘空间不足，请释放空间后重试。", err)
	case runtime.GOOS == "windows" && (errors.Is(err, syscall.Errno(32)) || errors.Is(err, syscall.Errno(33))):
		return installFailure("filesystem", stage, source, "安装文件正被占用。请关闭正在使用文件的程序，稍后重试。", err)
	case errors.Is(err, os.ErrPermission):
		return installFailure("permission", stage, source, "无法写入本机安装目录，请检查当前账户的文件夹权限。", err)
	default:
		return installFailure("filesystem", stage, source, "本机无法保存安装文件，请检查文件夹权限和可用空间。", err)
	}
}

func transferFailure(stage, raw string, status int, err error) error {
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	var known *InstallFailure
	if errors.As(err, &known) {
		return known
	}
	var pathErr *os.PathError
	var linkErr *os.LinkError
	var requestErr *url.Error
	if !errors.As(err, &requestErr) && (errors.As(err, &pathErr) || errors.As(err, &linkErr) || errors.Is(err, syscall.ENOSPC) || errors.Is(err, os.ErrPermission)) {
		return storageFailure(stage, err)
	}
	u, _ := url.Parse(raw)
	host := ""
	if u != nil {
		host = u.Hostname()
	}
	f := installFailure("network", stage, host, "下载源暂不可达："+host, errInstallNetwork)
	if status != 0 {
		f.NativeCode = fmt.Sprintf("HTTP %d", status)
		f.Message = fmt.Sprintf("下载源 %s 返回 HTTP %d。", host, status)
		f.Retryable = status == 408 || status == 429 || status >= 500
	}
	if err != nil {
		var dns *net.DNSError
		if errors.As(err, &dns) {
			f.Code = "dns"
			f.Retryable = !dns.IsNotFound
			f.Message = "无法解析下载域名：" + host
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			f.Code, f.Message = "incomplete", "下载中断，安装包不完整。请稍后重试。"
		}
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "certificate") || strings.Contains(lower, "tls:") || strings.Contains(lower, "tls handshake") {
			f.Code = "tls"
			f.Message = "下载证书验证失败，请检查系统时间与网络证书。"
			f.Retryable = false
		}
	}
	return f
}

type ComponentStatus struct {
	Status        string          `json:"status"`
	Operation     string          `json:"operation,omitempty"`
	TargetVersion string          `json:"targetVersion,omitempty"`
	Source        string          `json:"source,omitempty"`
	Phase         string          `json:"phase"`
	Message       string          `json:"message"`
	Notice        string          `json:"notice,omitempty"`
	Failure       *InstallFailure `json:"failure,omitempty"`
	UpdatedAt     string          `json:"updatedAt"`
}

func (m *toolManager) component(agent, kind, status, line string, failure *InstallFailure) {
	m.setComponent(agent, kind, ComponentStatus{Status: status, Message: line, Failure: failure})
}

// A task ends with the process, but the failed operation and its original
// target must travel with the component through restarts and later probes.
func (m *toolManager) beginComponent(agent, kind, target string) {
	op := "install"
	if target != "" {
		op = "update"
	}
	m.setComponent(agent, kind, ComponentStatus{Status: "running", Message: "正在准备安装", Operation: op, TargetVersion: target})
}

func (m *toolManager) setComponent(agent, kind string, c ComponentStatus) {
	line, failure := c.Message, c.Failure
	m.mu.Lock()
	s := m.states[agent]
	old := s.CLIInstall
	if kind == "gui" {
		old = s.GUIInstall
	}
	c.Phase, c.UpdatedAt = "prepare", time.Now().UTC().Format(time.RFC3339)
	if old != nil && old.Status == "running" && c.Operation == "" {
		c.Operation, c.TargetVersion = old.Operation, old.TargetVersion
		c.Source = old.Source
		c.Phase = old.Phase
		c.Notice = old.Notice
	}
	if kind == "cli" && c.Source == "" {
		c.Source = "npmmirror"
	}
	switch {
	case line == cliPathNotice:
		c.Notice = line
	case strings.Contains(line, "离线"):
		c.Source = "offline"
		c.Notice = ""
	case strings.Contains(line, "加速镜像"), strings.Contains(line, "代理加速源"):
		c.Source = "mirror"
	case strings.Contains(line, "微软商店直连源"), strings.Contains(line, "微软直连源"):
		c.Source = "rg-adguard"
	case strings.Contains(line, "微软商店"):
		c.Source = "msstore"
	case strings.Contains(line, "国内镜像暂不可用"), strings.Contains(line, "切换官方"):
		c.Source = "official"
		c.Notice = line
	case strings.Contains(line, "从国内镜像"):
		c.Source = "npmmirror"
		c.Notice = ""
	case strings.Contains(line, "官方"):
		c.Source = "official"
	}
	switch {
	case strings.Contains(line, "正在准备"):
		c.Phase = "prepare"
	case strings.Contains(line, "下载"):
		c.Phase = "download"
	case strings.Contains(line, "验证"), strings.Contains(line, "校验"):
		c.Phase = "verify"
	case strings.Contains(line, "授权"):
		c.Phase = "permission"
	case strings.Contains(line, "安装"):
		c.Phase = "install"
	}
	if c.Status == "ready" && c.Notice == cliPathNotice {
		c.Phase = "path"
	}
	if failure != nil {
		c.Phase = failure.Stage
		// Trust the structured record over keyword inference: the generic
		// fallback message contains "离线安装包", which used to mislabel the
		// source as "offline" for unrelated CLI failures.
		c.Source = failure.Source
		if failure.Code == "waiting-system" {
			c.Status = "waiting-system"
		}
	}
	if kind == "cli" {
		s.CLIInstall = &c
	} else {
		s.GUIInstall = &c
	}
	m.states[agent] = s
	m.mu.Unlock()
	if c.Status != "running" {
		// Serialize with successful probes retiring stale failures. Never
		// overwrite a newer result with a delayed write.
		m.inspectionMu.Lock()
		defer m.inspectionMu.Unlock()
		st := m.state(agent)
		if kind == "cli" && st.CLIInstall == &c || kind == "gui" && st.GUIInstall == &c {
			m.saveComponent(agent, kind, &c)
		}
	}
}

func (m *toolManager) saveComponent(agent, kind string, c *ComponentStatus) {
	_ = os.MkdirAll(filepath.Join(m.root, agent), 0700)
	data, _ := json.Marshal(c)
	_ = writePrivateFile(filepath.Join(m.root, agent, kind+"-status.json"), data)
}

// Only a positive probe of this component can resolve its failure. For
// beta.26 and earlier there is no operation field. An installed component
// with a newer managed release can only be updated, never installed again.
func (s *ToolStatus) reconcileInstall(kind string) *ComponentStatus {
	slot, installed, version, latest := &s.GUIInstall, s.GUIInstalled, s.GUIVersion, s.LatestGUI
	if kind == "cli" {
		slot, installed, version, latest = &s.CLIInstall, s.CLIInstalled, s.CLIVersion, s.LatestCLI
	}
	old := *slot
	if old == nil || old.Status != "failed" || old.Failure == nil || kind == "gui" && s.GUIRegistrationIssue {
		return nil
	}
	next := *old // prior snapshots can still reference the old status
	if old.Failure.Code == "probe" {
		// A completed local check settles a query failure even if it
		// confirms the component is missing. Don't claim it was installed.
		status := "ready"
		if !installed {
			status = "missing"
		}
		next = ComponentStatus{Status: status, Phase: "rechecked", Message: "已重新检测本机安装状态", UpdatedAt: time.Now().UTC().Format(time.RFC3339)}
	} else if !installed {
		return nil
	} else if old.Operation == "" && s.updatable(kind) {
		next.Operation, next.TargetVersion = "update", latest
	} else {
		if old.Operation == "update" && (old.TargetVersion == "" || !versionMeetsTarget(version, old.TargetVersion)) {
			return nil
		}
		next = ComponentStatus{Status: "ready", Phase: "rechecked", Message: "已重新检测到当前版本", UpdatedAt: time.Now().UTC().Format(time.RFC3339)}
	}
	*slot = &next
	return &next
}
func (m *toolManager) componentError(agent, kind string, err error) {
	if err == nil {
		m.component(agent, kind, "ready", "安装与检测完成", nil)
		return
	}
	if errors.Is(err, context.Canceled) {
		m.component(agent, kind, "cancelled", "已取消，已安装的部分保留", nil)
		return
	}
	var f *InstallFailure
	if errors.Is(err, errGUIProbe) {
		f = installFailure("probe", "probe", "local", errGUIProbe.Error(), err)
	} else if !errors.As(err, &f) && (errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.ENOSPC)) {
		f = storageFailure("install", err)
	} else if f == nil {
		// The friendly text stays generic for the UI, but the persisted status
		// keeps the underlying error (redacted) so support diagnostics show the
		// actual cause instead of a dead-end wrapper message.
		f = installFailure("installation", "install", "", installErrorMessage(err), err)
		f.Detail = redactInstallText(err.Error())
	}
	m.component(agent, kind, "failed", f.Message, f)
}

// Output is bounded and scrubbed before being retained locally. Never persist env.
var installSecretPattern = regexp.MustCompile(`(?i)(bearer\s+|(?:api[_-]?key|token|secret|password)[=: ]+)[^\s,;"']+`)
var installURLPattern = regexp.MustCompile(`https?://[^\s"'<>]+`)

func redactInstallText(s string) string {
	for _, prefix := range []string{homeDir(), os.Getenv("USERPROFILE")} {
		if prefix != "" {
			s = strings.ReplaceAll(s, prefix, "<USER>")
		}
	}
	s = installSecretPattern.ReplaceAllString(s, "${1}<REDACTED>")
	s = installURLPattern.ReplaceAllStringFunc(s, func(raw string) string {
		u, e := url.Parse(raw)
		if e != nil {
			return "<URL>"
		}
		u.User = nil
		u.RawQuery = ""
		u.Fragment = ""
		return u.String()
	})
	if len(s) > 12000 {
		s = s[len(s)-12000:]
	}
	return s
}

var diagnosticMu = make(chan struct{}, 1)

func (m *toolManager) diagnostic(agent, component, stage, source, output string, err error) {
	diagnosticMu <- struct{}{}
	defer func() { <-diagnosticMu }()
	dir := filepath.Join(m.root, "diagnostics")
	_ = os.MkdirAll(dir, 0700)
	path := filepath.Join(dir, agent+".jsonl")
	if st, e := os.Stat(path); e == nil && st.Size() > 1<<20 {
		_ = os.Remove(path + ".1")
		_ = os.Rename(path, path+".1")
	}
	result := "ok"
	if err != nil {
		result = redactInstallText(err.Error())
	}
	data, _ := json.Marshal(map[string]string{"at": time.Now().UTC().Format(time.RFC3339), "agent": agent, "component": component, "stage": stage, "source": source, "result": result, "output": redactInstallText(output)})
	f, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if e == nil {
		_, _ = f.Write(append(data, '\n'))
		_ = f.Close()
	}
}

// Read only the tail we actually publish. Desktop snapshots request this five
// times a second, so reading a full rotating log wastes MB/s while idle.
func readDiagnosticTail(r io.ReaderAt, size int64) []byte {
	start := max(int64(0), size-16000)
	data, _ := io.ReadAll(io.NewSectionReader(r, start, size-start))
	if start > 0 {
		// The first retained byte may be in the middle of a JSON record or
		// UTF-8 character. Keep complete records, as with the previous tail.
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			return data[i+1:]
		}
		return nil
	}
	return data
}

func (m *toolManager) diagnostics(agent string) string {
	var data []byte
	if f, err := os.Open(filepath.Join(m.root, "diagnostics", agent+".jsonl")); err == nil {
		if st, err := f.Stat(); err == nil {
			data = readDiagnosticTail(f, st.Size())
		}
		_ = f.Close()
	}
	statuses := m.snapshot()
	report, _ := json.MarshalIndent(map[string]any{"agent": agent, "os": m.goos, "arch": m.arch, "components": statuses, "log": string(data)}, "", "  ")
	return redactInstallText(string(report))
}
