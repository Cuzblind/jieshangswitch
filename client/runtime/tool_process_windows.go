//go:build windows

package clientruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type tailBuffer struct{ b []byte }

func (b *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	b.b = append(b.b, p...)
	if len(b.b) > 16384 {
		b.b = b.b[len(b.b)-16384:]
	}
	return n, nil
}
func runToolCommand(ctx context.Context, program string, args, env []string, install bool) (string, error) {
	var c *exec.Cmd
	if strings.EqualFold(filepath.Ext(program), ".cmd") || strings.EqualFold(filepath.Ext(program), ".bat") {
		// Only version probes use batch files. cmd.exe does not understand
		// Go's normal argv quoting. Keep the script path out of the command.
		if len(args) != 1 || args[0] != "--version" || strings.ContainsAny(program, "\"\r\n") {
			return "", os.ErrInvalid
		}
		c = hidden(exec.CommandContext(ctx, filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")))
		c.SysProcAttr.CmdLine = `cmd.exe /d /v:off /s /c ""%JIESHANGAI_CLI_FILE%" --version"`
		if env == nil {
			env = os.Environ()
		}
		env = append(env, "JIESHANGAI_CLI_FILE="+program)
	} else {
		c = hidden(exec.CommandContext(ctx, program, args...))
	}
	c.Env = env
	c.Stdin = nil
	c.WaitDelay = 2 * time.Second
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(job)
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return "", err
	}
	c.Cancel = func() error {
		_ = windows.TerminateJobObject(job, 1)
		if c.Process != nil {
			return c.Process.Kill()
		}
		return nil
	}
	var b tailBuffer
	c.Stdout = &b
	c.Stderr = &b
	if err = c.Start(); err != nil {
		return "", err
	}
	h, e := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(c.Process.Pid))
	if e != nil {
		_ = c.Process.Kill()
		_ = c.Wait()
		return "", e
	}
	e = windows.AssignProcessToJobObject(job, h)
	windows.CloseHandle(h)
	if e != nil {
		_ = c.Process.Kill()
		_ = c.Wait()
		return "", e
	}
	err = c.Wait()
	return string(b.b), err
}
func launchToolTerminal(agent string, e toolEntry, secret string, env []string) error {
	return launchWindowsCLI(agent, secret, e)
}

// WindowsApps (MSIX) folders deny CreateProcess to normal callers — the beta.5
// field launch died with "fork/exec ...Claude.exe: Access is denied". The
// Start-menu route is the supported one: activate
// shell:AppsFolder\<PackageFamilyName>!<ApplicationId> through the shell.
func shellActivateTarget(info guiInfo) string {
	if info.Family == "" || info.AppID == "" {
		return ""
	}
	return `shell:AppsFolder\` + info.Family + "!" + info.AppID
}

func shellActivate(target string) error {
	shell32 := windows.NewLazySystemDLL("shell32.dll")
	open := shell32.NewProc("ShellExecuteW")
	verb, _ := windows.UTF16PtrFromString("open")
	file, _ := windows.UTF16PtrFromString(target)
	dir, _ := windows.UTF16PtrFromString(homeDir())
	rc, _, _ := open.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), 0, uintptr(unsafe.Pointer(dir)), 1) // SW_SHOWNORMAL
	if rc <= 32 {                                                                                                              // >32 means success; 5 = SE_ERR_ACCESSDENIED etc.
		return fmt.Errorf("桌面版启动失败（code %d）：%w", int32(rc), syscall.Errno(rc))
	}
	return nil
}

func startGUI(info guiInfo, agent string, env []string) error {
	if target := shellActivateTarget(info); target != "" {
		if agent == "codex" {
			// Shell activation does not inherit our process env; codex keys ride
			// the persisted user variable (install.ps1 Set-CodexProcessEnv). The
			// broadcast is a best-effort refresh so Explorer-brokered launches
			// see a value written earlier this session.
			if os.Getenv("RELAY_HOME") == "" {
				if err := verifyCodexUserKey(env); err != nil {
					return err
				}
			}
			_ = broadcastEnvironment()
		}
		err := shellActivate(target)
		if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return err
		}
		// The package can be replaced between inspection and activation.
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		fresh, lookupErr := inspectGUI(ctx, agent)
		if lookupErr == nil && fresh.Family != "" {
			script := `
$ErrorActionPreference = 'Stop'
$prefix = $env:JIESHANGAI_GUI_FAMILY + '!'
$ids = @(Get-StartApps | ForEach-Object { $_.AppID } | Where-Object {
  $_ -and $_.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)
})
if ($ids -contains $env:JIESHANGAI_GUI_ID) {
  $env:JIESHANGAI_GUI_ID
} elseif ($ids.Count -eq 1) {
  $ids[0]
}`
			out, listErr := runToolCommand(ctx, powershell(), []string{"-NoProfile", "-NonInteractive", "-Command", script}, append(cmdEnv(), "JIESHANGAI_GUI_FAMILY="+fresh.Family, "JIESHANGAI_GUI_ID="+fresh.Family+"!"+fresh.AppID), false)
			if id := strings.TrimSpace(out); listErr == nil && strings.HasPrefix(strings.ToLower(id), strings.ToLower(fresh.Family)+"!") && !strings.ContainsAny(id, "\r\n") {
				if retryErr := shellActivate(`shell:AppsFolder\` + id); !errors.Is(retryErr, windows.ERROR_FILE_NOT_FOUND) {
					return retryErr
				}
			}
		}
		return fmt.Errorf("%w。请在「已安装的应用」中找到 %s 并选择修复，再重新打开。", errGUIStartItemMissing, agentName(agent))
	}
	c := exec.Command(info.Path)
	c.Env = env
	c.Dir = homeDir()
	if e := c.Start(); e != nil {
		return e
	}
	go c.Wait()
	return nil
}
func guiIsRunning(info guiInfo) bool {
	// Only inspect the image paths of matching executable names. Starting
	// PowerShell and querying every process made each model change wait.
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return true // defer a config rewrite when the running state is unknown
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	name := filepath.Base(info.Path)
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), name) {
			continue
		}
		process, openErr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, entry.ProcessID)
		if openErr == windows.ERROR_INVALID_PARAMETER {
			continue // process exited since the snapshot
		}
		if openErr != nil {
			return true
		}
		path := make([]uint16, 32768)
		size := uint32(len(path))
		queryErr := windows.QueryFullProcessImageName(process, 0, &path[0], &size)
		windows.CloseHandle(process)
		if queryErr != nil || strings.EqualFold(windows.UTF16ToString(path[:size]), info.Path) {
			return true
		}
	}
	return err != windows.ERROR_NO_MORE_FILES
}
func guiConfigDirs() (string, string) {
	normal, third, _ := resolveGUIConfigDirs()
	return normal, third
}
func guiManagedElsewhere() bool {
	return claudeWindowsManaged()
}
